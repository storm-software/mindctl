package control

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// harness is a kind of agent mindctl knows how to run.
type harness struct {
	Harness
	command string
	open    func(openOptions, func(event)) (session, error)
	probe   func(dir string, env []string) ([]Model, error)
	// perTurn harnesses take new settings with each turn. The others are
	// reopened when a thread's settings change.
	perTurn bool
	// cut returns where the harness has to cut its history so that it ends
	// before items[index], a user message. An empty cut starts afresh.
	cut func(items []*Item, index int) string
	// interactive returns the command that continues a session in the
	// harness's own interface, and the ID of the session it runs in. It is only
	// set for a harness whose headless sessions and interface share their
	// history in both directions.
	interactive func(openOptions) (arguments []string, native string, err error)
}

// cutAtHead suits harnesses that identify a point by its last message.
func cutAtHead(items []*Item, index int) string { return items[index].Head }

// cutAtTurn suits harnesses that identify a point by its last turn.
func cutAtTurn(items []*Item, index int) string {
	for index--; index >= 0; index-- {
		if items[index].NativeTurn == ttyTurn {
			return "" // The turns since then have no ID to cut at.
		}
		if items[index].NativeTurn != "" {
			return items[index].NativeTurn
		}
	}
	return ""
}

var allPermissions = []Permission{Supervised, AutoEdit, Auto, FullAccess}

// ACP has no reviewer of its own, so it offers no Auto.
var acpPermissions = []Permission{Supervised, AutoEdit, FullAccess}

// ACPAgent is an agent that is started as a command and speaks the Agent
// Client Protocol.
type ACPAgent struct {
	ID, Name, Command string
	Args              []string
}

func defaultHarnesses() []harness {
	acp := acpPermissions
	return []harness{
		{Harness: Harness{ID: "claude", Name: "Claude Code", Permissions: allPermissions, Plan: true, Steer: true, Accounts: true},
			command: "claude", open: openClaude, probe: probeClaude, cut: cutAtHead, interactive: claudeInteractive},
		{Harness: Harness{ID: "codex", Name: "Codex", Permissions: allPermissions, Plan: true, Steer: true, Accounts: true},
			command: "codex", open: openCodex, probe: probeCodex, perTurn: true, cut: cutAtTurn, interactive: codexInteractive},
		// Cursor's own interface does not see the sessions that ACP starts, nor
		// the other way round. OpenCode's was not checked.
		// Cursor refuses a folder that nobody trusted in its terminal. Adding the
		// project was that decision; commands and edits still ask.
		{Harness: Harness{ID: "cursor", Name: "Cursor", Permissions: acp, Plan: true},
			command: "cursor-agent", open: openACP("cursor-agent", "acp", "--trust"), probe: probeACP("cursor-agent", "acp", "--trust")},
		{Harness: Harness{ID: "opencode", Name: "OpenCode", Permissions: acp, Plan: true},
			command: "opencode", open: openACP("opencode", "acp"), probe: probeACP("opencode", "acp")},
	}
}

func (m *Manager) harness(id string) (harness, error) {
	for _, harness := range m.kinds {
		if harness.ID == id {
			return harness, nil
		}
	}
	return harness{}, fail("unknown harness " + id)
}

// Harnesses lists the agents and, for those installed, their models. The list
// is kept until refresh, because asking starts each agent once.
func (m *Manager) Harnesses(refresh bool) []Harness {
	m.probing.Lock()
	defer m.probing.Unlock()
	if m.probed != nil && !refresh {
		return m.probed
	}
	found := make([]Harness, len(m.kinds))
	var group sync.WaitGroup
	for index, kind := range m.kinds {
		found[index] = kind.Harness
		found[index].Models = []Model{}
		found[index].Interactive = kind.interactive != nil && ttySupported
		// An agent on another machine has no command here.
		if _, err := exec.LookPath(kind.command); err != nil && kind.command != "" {
			continue
		}
		found[index].Installed = true
		group.Go(func() {
			models, err := kind.probe(m.dir, m.env)
			if err != nil {
				found[index].Error = err.Error()
				return
			}
			for position := range models {
				if models[position].Efforts == nil {
					models[position].Efforts = []string{}
				}
			}
			found[index].Models = models
		})
	}
	group.Wait()
	m.probed = found
	return found
}

// Tool is a program that threads need to publish their work.
type Tool struct {
	ID        string `json:"id"`
	Installed bool   `json:"installed"`
	// Error says what is wrong with an installed tool.
	Error string `json:"error,omitempty"`
}

// Tools reports whether this machine can commit, push and open pull
// requests, so that a missing login shows before a thread needs it.
func (m *Manager) Tools() []Tool {
	tools := []Tool{{ID: "git"}, {ID: "gh"}}
	for index := range tools {
		_, err := exec.LookPath(tools[index].ID)
		tools[index].Installed = err == nil
	}
	if tools[1].Installed {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := run(ctx, m.dir, m.env, "gh", "auth", "status"); err != nil {
			tools[1].Error = "not signed in to GitHub; run `gh auth login` on this machine"
		}
	}
	return tools
}

// ambient are variables a Claude Code session sets for its children. An agent
// that inherits them would think it runs inside that session.
var ambient = []string{
	"CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_PLUGIN_DIRS", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS",
	// Git sets these for its hooks. They name a repository other than the thread's.
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
}

// agentEnv removes secrets, which belong to mindctl and not to the commands
// an agent runs, and the ambient variables from an environment.
func agentEnv(environ, secrets []string) []string {
	remove := map[string]bool{}
	for _, name := range append(append([]string{}, ambient...), secrets...) {
		remove[name] = true
	}
	kept := []string{}
	for _, pair := range environ {
		if name, _, _ := strings.Cut(pair, "="); !remove[name] {
			kept = append(kept, pair)
		}
	}
	return kept
}
