// Package contextbridge implements the parts of mindctl-context-manager that
// need the agent's machine: running commands in a sandbox, reading project
// files, fetching URLs, and remembering a session's decisions and tasks.
package contextbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Approval is what the user allowed the bridge to do in one project. The zero
// value allows nothing.
type Approval struct {
	// Run allows sandboxed commands and indexing project files.
	Run bool `json:"run,omitempty"`
	// Read lists directories outside the project that commands may also read.
	Read []string `json:"read,omitempty"`
	// Fetch lists the hosts, as host or host:port, that URLs may name.
	Fetch []string `json:"fetch,omitempty"`
	// Remember allows notes about decisions, tasks and touched paths.
	Remember bool `json:"remember,omitempty"`
	// Hooks lets Claude Code record touched paths and resume by itself.
	Hooks bool `json:"hooks,omitempty"`
}

func approvalsPath(home string) string {
	return filepath.Join(home, ".mindctl", "context-approvals.json")
}

// Approvals reads every approval by project directory. An unreadable file is an
// error, so damage never widens access.
func Approvals(home string) (map[string]Approval, error) {
	approvals := map[string]Approval{}
	body, err := os.ReadFile(approvalsPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return approvals, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read context approvals: %w", err)
	}
	if err := json.Unmarshal(body, &approvals); err != nil {
		return nil, fmt.Errorf("%s is damaged; delete it and approve again", approvalsPath(home))
	}
	return approvals, nil
}

// ApprovalFor returns the approval for exactly directory. Parent directories do
// not count, so approving one project never covers another.
func ApprovalFor(home, directory string) (Approval, error) {
	approvals, err := Approvals(home)
	if err != nil {
		return Approval{}, err
	}
	directory, err = filepath.EvalSymlinks(directory)
	return approvals[directory], err
}

// SetApproval replaces the approval for directory; nil removes it.
func SetApproval(home, directory string, approval *Approval) error {
	directory, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return err
	}
	approvals, err := Approvals(home)
	if err != nil {
		return err
	}
	delete(approvals, directory)
	if approval != nil {
		approvals[directory] = *approval
	}
	body, err := json.MarshalIndent(approvals, "", "  ")
	if err != nil {
		return err
	}
	path := approvalsPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "context-approvals-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, err = temporary.Write(append(body, '\n'))
	if err := errors.Join(err, temporary.Close()); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}
