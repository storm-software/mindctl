package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/storm-software/mindctl/internal/config"
)

const (
	contextManagerName = "mindctl-context-manager"
	// contextManagerServer is short because clients build tool names from it
	// and the plugin name, and some providers reject names over 64 characters.
	contextManagerServer = "ctx"
)

// contextManagerSettings returns the settings that decide which clients setup
// gives the bridge. A missing or unreadable config means the defaults.
func contextManagerSettings() config.ContextManagerConfig {
	path, err := userConfigPath()
	if err != nil {
		return config.ContextManagerConfig{}
	}

	cfg, _, err := config.ReadSynced(path)
	if err != nil {
		return config.ContextManagerConfig{}
	}
	return cfg.ContextManager
}

func claudeContextManagerPath(home string) string {
	return filepath.Join(home, ".mindctl", "context-manager")
}

func claudeContextManagerManifest(home string) string {
	return filepath.Join(claudeContextManagerPath(home), ".claude-plugin", "plugin.json")
}

// installClaudeContextManager writes a plugin that starts the bridge and adds
// it to the plugin directories Claude Code loads in every session. It returns
// what it did for the setup message and whether env changed.
func installClaudeContextManager(home string, env *orderedObject) (string, bool, error) {
	path := claudeContextManagerPath(home)
	manifest := map[string]any{
		"name":        contextManagerName,
		"version":     "0.1.0",
		"description": "Retrieves large tool results that Mindctl keeps outside the prompt.",
		"keywords":    []string{"mindctl-managed"},
		"mcpServers": map[string]any{contextManagerServer: map[string]any{
			"command": mindctlCommand(), "args": []string{"context", "serve"},
		}},
	}
	// Hooks exist only after `mindctl context allow --hooks`, and each run
	// checks the approval of its own project.
	if contextHooksApproved(home) {
		hook := []any{map[string]any{"type": "command", "command": shellQuote(mindctlCommand()) + " context hook", "timeout": 10}}
		manifest["hooks"] = map[string]any{
			"SessionStart": []any{map[string]any{"hooks": hook}},
			"PostToolUse":  []any{map[string]any{"matcher": "Edit|Write|NotebookEdit", "hooks": hook}},
		}
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", false, err
	}

	written, err := writeManagedFile(claudeContextManagerManifest(home), claudeCacheManagerMarker, append(body, '\n'), 0600)
	if err != nil {
		return "", false, fmt.Errorf("write %s: %w", contextManagerName, err)
	}

	if written == "" {
		return fmt.Sprintf("left %s alone because mindctl did not write it", path), false, nil
	}

	dirs := claudePluginDirList(env)
	if slices.Contains(dirs, path) {
		return fmt.Sprintf("%s %s at %s", written, contextManagerName, path), false, nil
	}

	setClaudePluginDirList(env, append(dirs, path))
	return fmt.Sprintf("%s %s at %s", written, contextManagerName, path), true, nil
}

// uninstallClaudeContextManager removes the plugin mindctl wrote and its
// directory entry, and reports whether env changed.
func uninstallClaudeContextManager(home string, env *orderedObject) (bool, error) {
	path := claudeContextManagerPath(home)
	if owned, err := managedFileOwned(claudeContextManagerManifest(home), claudeCacheManagerMarker); err != nil || !owned {
		return false, err
	}

	dirs := claudePluginDirList(env)
	kept := slices.DeleteFunc(slices.Clone(dirs), func(dir string) bool { return dir == path })
	if len(kept) != len(dirs) {
		setClaudePluginDirList(env, kept)
	}

	if _, err := removeManagedFile(claudeContextManagerManifest(home), claudeCacheManagerMarker); err != nil {
		return false, err
	}

	// Files the user added keep their directories.
	_ = os.Remove(filepath.Dir(claudeContextManagerManifest(home)))
	_ = os.Remove(path)
	return len(kept) != len(dirs), nil
}

var (
	codexContextTable = regexp.MustCompile(`^\s*\[\s*mcp_servers\s*\.\s*"?` + contextManagerName + `"?\s*(\]|\.)`)
	codexContextArgs  = regexp.MustCompile(`^\s*args\s*=\s*\[\s*["']context["']\s*,\s*["']serve["']\s*,?\s*\]\s*(#.*)?$`)
	codexCommandLine  = regexp.MustCompile(`^\s*command\s*=`)
	codexInlineMCP    = regexp.MustCompile(`^\s*mcp_servers\s*=`)
)

// contextManagerTable returns the line range of the server's own table, and
// whether mindctl wrote it. Ownership follows the args, because Codex drops
// comments when it rewrites config.toml.
func (d *codexDocument) contextManagerTable() (start, end int, owned bool) {
	start = slices.IndexFunc(d.lines, func(line string) bool {
		match := codexContextTable.FindStringSubmatch(line)
		return match != nil && match[1] == "]"
	})
	if start < 0 {
		return -1, -1, false
	}

	end = len(d.lines)
	if next := slices.IndexFunc(d.lines[start+1:], codexTableHeader.MatchString); next >= 0 {
		end = start + 1 + next
	}

	return start, end, slices.ContainsFunc(d.lines[start:end], codexContextArgs.MatchString)
}

// addContextManager registers the bridge with Codex. An existing registration
// keeps its other settings, such as tool approvals, and gets the current
// command; one mindctl did not write is left alone.
func (d *codexDocument) addContextManager() (string, error) {
	command := "command = " + strconv.Quote(mindctlCommand())
	start, end, owned := d.contextManagerTable()
	if owned {
		if index := slices.IndexFunc(d.lines[start:end], codexCommandLine.MatchString); index >= 0 {
			d.lines[start+index] = command
		} else {
			d.lines = slices.Insert(d.lines, start+1, command)
		}
		return "refreshed " + contextManagerName, nil
	}

	settings, err := parseCodexConfig([]byte(strings.Join(d.lines, "\n") + "\n"))
	if err != nil {
		return "", err
	}

	if start >= 0 || settings.IsSet("mcp_servers."+contextManagerName) || slices.ContainsFunc(d.lines[:d.topLevelEnd()], codexInlineMCP.MatchString) {
		return "left the existing MCP servers alone and skipped " + contextManagerName, nil
	}

	block := []string{
		codexProviderComment,
		"[mcp_servers." + contextManagerName + "]",
		command,
		`args = ["context", "serve"]`,
		`env_vars = ["` + gatewayTokenEnv + `"]`,
	}
	// Setup rewrites the hooks block at the end of the file, so staying above
	// it keeps repeated setups from reordering the config.
	if hooks := slices.Index(d.lines, codexHooksBegin); hooks >= 0 {
		d.lines = slices.Insert(d.lines, hooks, append(block, "")...)
		return "added " + contextManagerName, nil
	}

	if len(d.lines) > 0 {
		d.lines = append(d.lines, "")
	}
	d.lines = append(d.lines, block...)
	return "added " + contextManagerName, nil
}

// removeContextManager deletes the server mindctl registered, including tables
// Codex nested under it: left behind, they would define a server that has no
// command and break the whole file.
func (d *codexDocument) removeContextManager() bool {
	if _, _, owned := d.contextManagerTable(); !owned {
		return false
	}

	for {
		start := slices.IndexFunc(d.lines, codexContextTable.MatchString)
		if start < 0 {
			break
		}

		end := len(d.lines)
		if next := slices.IndexFunc(d.lines[start+1:], codexTableHeader.MatchString); next >= 0 {
			end = start + 1 + next
			// Comments directly above the next table belong to it.
			for end > start+1 && strings.HasPrefix(strings.TrimSpace(d.lines[end-1]), "#") {
				end--
			}
		}

		if start > 0 && strings.TrimSpace(d.lines[start-1]) == codexProviderComment {
			start--
		}
		d.lines = slices.Delete(d.lines, start, end)
	}

	for len(d.lines) > 0 && strings.TrimSpace(d.lines[len(d.lines)-1]) == "" {
		d.lines = d.lines[:len(d.lines)-1]
	}

	return true
}

// servesHarnesses reports whether a gateway listening on address is the one
// harness setup connects clients to. Any other, such as a test instance, must
// not change their settings.
func servesHarnesses(address string) bool {
	_, port, err := net.SplitHostPort(address)
	return err == nil && strings.HasSuffix(routerOrigin, ":"+port)
}

// reconcileContextManager brings clients already connected to the router up to
// date when the gateway starts, so an upgrade needs no second setup. It changes
// only the bridge registration. It returns one content-free line per client it
// changed or could not change.
func reconcileContextManager(home string, settings config.ContextManagerConfig) []string {
	var lines []string
	report := func(name string, enabled, changed bool, err error) {
		switch {
		case err != nil:
			lines = append(lines, fmt.Sprintf("%s could not be updated for %s; run `mindctl --%s`", contextManagerName, name, name))
		case changed && enabled:
			lines = append(lines, fmt.Sprintf("%s registered for %s", contextManagerName, name))
		case changed:
			lines = append(lines, fmt.Sprintf("%s removed from %s", contextManagerName, name))
		}
	}

	if state, err := claudeState(home); err == nil && state == harnessConnected {
		changed := false
		enabled := settings.EnabledByDefault()
		err := editClaudeSettings(home, func(settings *orderedObject) (bool, error) {
			var installErr error
			_, err := editClaudeEnvObject(settings, func(env *orderedObject) bool {
				if enabled {
					_, changed, installErr = installClaudeContextManager(home, env)
				} else {
					changed, installErr = uninstallClaudeContextManager(home, env)
				}
				return changed
			})
			return changed, errors.Join(err, installErr)
		})
		report("claude", enabled, changed, err)
	}

	if state, err := codexState(home); err == nil && state == harnessConnected {
		document, err := readCodexDocument(home)
		changed, enabled := false, settings.EnabledForCodex()
		if err == nil {
			before := strings.Join(document.lines, "\n")
			if enabled {
				_, err = document.addContextManager()
			} else {
				document.removeContextManager()
			}
			if changed = strings.Join(document.lines, "\n") != before; err == nil && changed {
				err = document.write(requireCodexRouted)
			}
		}
		report("codex", enabled, changed, err)
	}

	return lines
}

// contextManagerStatus describes each client's bridge registration.
func contextManagerStatus(home string) []string {
	registered := func(name string, ok bool, setup string) string {
		if ok {
			return fmt.Sprintf("✓ %s: %s is registered", name, contextManagerName)
		}
		return fmt.Sprintf("• %s: not registered; %s", name, setup)
	}

	claude := false
	if body, _, err := readSetupFile(claudeSettingsPath(home)); err == nil {
		if settings, err := decodeOrderedObject(body); err == nil {
			_, _ = editClaudeEnvObject(&settings, func(env *orderedObject) bool {
				claude = slices.Contains(claudePluginDirList(env), claudeContextManagerPath(home))
				return false
			})
		}
	}
	if _, err := os.Stat(claudeContextManagerManifest(home)); err != nil {
		claude = false
	}

	codex := false
	if document, err := readCodexDocument(home); err == nil {
		start, _, _ := document.contextManagerTable()
		codex = start >= 0
	}

	return []string{
		registered("Claude Code", claude, "run `mindctl --claude`"),
		registered("Codex", codex, "optional: set `codex: true` under `context_manager` and run `mindctl --codex`"),
		"• Cursor: unsupported; tool results are always sent in full because Mindctl cannot verify which session a Cursor request belongs to",
	}
}
