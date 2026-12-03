package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"orchard/internal/config"
	"orchard/internal/git"
)

const setupTimeout = 10 * time.Minute

// AddWorktree creates a worktree for branch and prepares it with the
// matching [[setup]] blocks. A failed setup step leaves the worktree in
// place: the path comes back together with the error.
func AddWorktree(cfg *config.Config, repo git.Repo, branch string) (string, error) {
	path, err := git.AddWorktree(repo.Path, branch)
	if err != nil {
		return "", err
	}
	if err := Setup(cfg.SetupsFor(repo.Path), repo.Main().Path, path); err != nil {
		return path, fmt.Errorf("setup: %w", err)
	}
	return path, nil
}

// Setup applies each block to the worktree at dst, copying and linking from
// the main checkout at src. Every step runs even after a failure; the errors
// are joined.
func Setup(setups []config.Setup, src, dst string) error {
	var errs []error
	for _, s := range setups {
		for _, pattern := range s.Copy {
			errs = append(errs, eachMatch(src, dst, pattern, copyPath))
		}
		for _, pattern := range s.Link {
			errs = append(errs, eachMatch(src, dst, pattern, os.Symlink))
		}
		if s.Run != "" {
			errs = append(errs, run(dst, s.Run))
		}
	}
	return errors.Join(errs...)
}

// eachMatch applies op(from, to) to every path matching pattern under src
// whose counterpart under dst doesn't exist yet.
func eachMatch(src, dst, pattern string, op func(from, to string) error) error {
	matches, err := filepath.Glob(filepath.Join(src, pattern))
	if err != nil {
		return err
	}
	var errs []error
	for _, from := range matches {
		rel, err := filepath.Rel(src, from)
		if err != nil {
			continue
		}
		to := filepath.Join(dst, rel)
		if _, err := os.Lstat(to); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := op(from, to); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}

// copyPath copies a file, or a directory recursively, keeping modes and
// recreating symlinks as they are.
func copyPath(from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		target := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm())
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		return copyFile(path, target, info.Mode().Perm())
	})
}

func copyFile(from, to string, mode fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func run(dir, command string) error {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return fmt.Errorf("%s: %w: %s", command, err, lines[len(lines)-1])
}
