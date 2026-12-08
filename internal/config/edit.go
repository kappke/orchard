package config

import (
	"bytes"
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Example is config.example.toml: every option, commented, with the
// built-in defaults.
//
//go:embed config.example.toml
var Example string

// EnsureFile creates the config file from Example when there is none, so it
// can be edited by hand. The example's values are the defaults, so nothing
// changes until it is edited.
func EnsureFile() error {
	if _, err := os.Stat(Path()); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(Path()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(Path(), []byte(Example), 0o644)
}

// AppendRoutine adds r as a [[routines]] block at the end of the config
// file, leaving the rest (comments included) as it is.
func AppendRoutine(r Routine) error {
	if err := EnsureFile(); err != nil {
		return err
	}
	data, err := os.ReadFile(Path())
	if err != nil {
		return err
	}
	var block bytes.Buffer
	enc := toml.NewEncoder(&block)
	enc.Indent = ""
	if err := enc.Encode(struct {
		Routines []Routine `toml:"routines"`
	}{[]Routine{r}}); err != nil {
		return err
	}
	text := strings.TrimRight(string(data), "\n") + "\n\n" + block.String()
	if _, err := toml.Decode(text, &Config{}); err != nil {
		return err
	}
	tmp := Path() + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, Path())
}
