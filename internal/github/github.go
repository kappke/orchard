// Package github reads pull requests through the gh CLI.
package github

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type PR struct {
	Number         int    `json:"number"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	IsDraft        bool   `json:"isDraft"`
	ReviewDecision string `json:"reviewDecision"`
	Rollup         []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		State      string `json:"state"`
	} `json:"statusCheckRollup"`
}

type Checks int

const (
	NoChecks Checks = iota
	Passing
	Pending
	Failing
)

// Checks summarizes the status check rollup: any failure wins, then
// anything still running.
func (p PR) Checks() Checks {
	if len(p.Rollup) == 0 {
		return NoChecks
	}
	result := Passing
	for _, c := range p.Rollup {
		state := c.State
		if state == "" {
			state = c.Conclusion
			if c.Status != "COMPLETED" {
				state = "PENDING"
			}
		}
		switch state {
		case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
			return Failing
		case "PENDING", "EXPECTED":
			result = Pending
		}
	}
	return result
}

// OpenPRs lists open pull requests whose head is branch, for the GitHub repo
// of the checkout in dir.
func OpenPRs(dir, branch string) ([]PR, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "pr", "list", "--head", branch, "--state", "open",
		"--json", "number,title,url,isDraft,reviewDecision,statusCheckRollup")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			first, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n")
			return nil, fmt.Errorf("%s", first)
		}
		return nil, err
	}
	var prs []PR
	return prs, json.Unmarshal(out, &prs)
}
