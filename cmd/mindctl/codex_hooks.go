package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed codex-status.sh
var codexStatusScript string

//go:embed codex-directive.sh
var codexDirectiveScript string

//go:embed codex-cache.sh
var codexCacheScript string

const (
	codexCacheMarker     = "<!-- mindctl managed codex cache -->"
	codexStatusMarker    = "<!-- mindctl managed codex status -->"
	codexDirectiveMarker = "<!-- mindctl managed codex directive -->"
	codexHooksBegin      = "# >>> mindctl managed hooks >>>"
	codexHooksEnd        = "# <<< mindctl managed hooks <<<"
	// codexHooksFeatureMarker ends the features.hooks line setup added, so
	// uninstall removes only a line mindctl wrote.
	codexHooksFeatureMarker = "# mindctl: hooks"
	// codexCacheSettingMarker ends the cache-related settings setup added.
	codexCacheSettingMarker = "# mindctl: cache"
	// codexAutoCompact compacts at 70% of the smallest common Codex window
	// (258k) instead of Codex's 90%. One fixed number has to suit every model
	// Mindctl may route to; Codex caps it at 90% of the model's own window.
	codexAutoCompact = "model_auto_compact_token_limit = 180000"
	codexStatusLine  = `status_line = ["model-with-reasoning", "current-dir", "context-used", "five-hour-limit", "weekly-limit"]`
)

var (
	codexHookGroupHeader = regexp.MustCompile(`^\s*\[\[\s*hooks\s*\.\s*(\w+)\s*\]\]\s*(#.*)?$`)
	codexHookCommand     = regexp.MustCompile(`^\s*command\s*=\s*(".*"|'.*')\s*(#.*)?$`)
	// codexHooksConflict matches a top-level hooks or features value, which
	// the [[hooks.*]] registrations or a features.hooks key would collide with.
	codexHooksConflict   = regexp.MustCompile(`^\s*(hooks|features)\s*=`)
	codexHooksTable      = regexp.MustCompile(`^\s*\[\s*hooks\s*\]\s*(#.*)?$`)
	codexInlineTUI       = regexp.MustCompile(`^\s*tui\s*=`)
	codexTopLevelCompact = regexp.MustCompile(`^\s*model_auto_compact_token_limit\s*=`)
)

func codexStatusPath(home string) string {
	return filepath.Join(home, ".mindctl", "codex-status.sh")
}

func codexDirectivePath(home string) string {
	return filepath.Join(home, ".mindctl", "codex-directive.sh")
}

func codexCachePath(home string) string {
	return filepath.Join(home, ".mindctl", "codex-cache.sh")
}

// codexSkill is a Codex skill. One with Args runs that mindctl command; the
// directive hook answers the same prompt without a model turn, and the skill is
// the fallback when the hook does not fire. One without Args is instructions
// only.
type codexSkill struct {
	Name, Description, Title, Args, Instructions string
}

var codexSkills = []codexSkill{
	{
		Name:         "mindctl-on",
		Description:  "Route Codex through the Mindctl router again (turn it back on).",
		Title:        "Turn Mindctl routing on",
		Args:         "on --codex",
		Instructions: "Then report the result and tell the user the change takes effect on their next\n`codex` launch. Do not alter any other Codex settings.",
	},
	{
		Name:         "mindctl-off",
		Description:  "Route Codex to its default provider again (turn the Mindctl router off).",
		Title:        "Turn Mindctl routing off",
		Args:         "off --codex",
		Instructions: "Then report the result and tell the user the change takes effect on their next\n`codex` launch and can be reversed with `$mindctl-on`. Do not uninstall the\nrouter or alter any other Codex settings.",
	},
	{
		Name:         "mindctl-status",
		Description:  "Show whether Codex is routing through the Mindctl router or using its default provider.",
		Title:        "Mindctl router status",
		Args:         "status codex",
		Instructions: "Then summarize the result in one line. Do not change any configuration.",
	},
	{
		Name:        "mindctl-handoff",
		Description: "Write a session handoff so a fresh Codex session can continue this work without the transcript.",
		Title:       "Hand off to a fresh session",
		Instructions: "Write a handoff that lets a fresh session continue this work without the\ntranscript. Cover the objective, decisions made, current state (files, commands,\nand IDs exactly), what is left, and what not to redo. Do not run commands or\nchange files.\n\n" +
			"Reply with the handoff only, written as the first message of the new session,\nthen one last line telling the user to copy it, run `/new`, and paste it.",
	},
	{
		Name:        "mindctl-workers",
		Description: "Split the task between worker agents that mindctl starts, each on a Git branch of its own, and merge their work.",
		Title:       "Split the task between workers",
		Instructions: "This works in a thread that mindctl started (`MINDCTL_AGENT_TOKEN` is set). Otherwise say so and stop.\n\n" +
			"Run `mindctl thread --help` and follow it: commit what the workers need, start one worker for each independent\npart with `mindctl thread create` and a prompt that says all it needs to know, wait with `mindctl thread wait`,\nthen review each worker's branch and merge it into yours.",
	},
}

func codexSkillPath(home, name string) string {
	return filepath.Join(home, ".codex", "skills", name, "SKILL.md")
}

func codexSkillMarker(name string) string {
	return "<!-- mindctl managed " + name + " skill -->"
}

func renderCodexSkill(skill codexSkill, command string) []byte {
	action := "follow these instructions."
	if skill.Args != "" {
		action = fmt.Sprintf("run exactly:\n\n```bash\n%s %s\n```", command, skill.Args)
	}

	return fmt.Appendf(nil, `---
name: %s
description: %q
---

%s

# %s

When the user invokes `+"`$%s`"+`, %s

%s
`, skill.Name, skill.Description, codexSkillMarker(skill.Name), skill.Title, skill.Name, action, skill.Instructions)
}

// mindctlCommand returns how the installed hooks and skills invoke mindctl:
// the bare name when it is on PATH, otherwise this executable's path.
func mindctlCommand() string {
	if _, err := exec.LookPath("mindctl"); err == nil {
		return "mindctl"
	}

	if path, err := os.Executable(); err == nil {
		return path
	}

	return "mindctl"
}

// shellQuote quotes value as one single-quoted shell word.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// codexHook registers command for one Codex lifecycle event.
type codexHook struct {
	event, command string
}

// installCodexHelpers writes the status, directive, and cache hooks and the
// skills, then registers the hooks in document. The status hook runs on every
// session, so hooks are registered only when it is mindctl's own; each other
// hook is registered only when it is too.
func installCodexHelpers(home string, document *codexDocument) ([]string, error) {
	command := mindctlCommand()
	var notes []string

	document.removeManagedHooks(home)
	document.addCacheSettings()
	statusPath, directivePath, cachePath := codexStatusPath(home), codexDirectivePath(home), codexCachePath(home)
	if document.hooksConflict() {
		notes = append(notes, "skipped the Codex status hooks because config.toml already defines hooks in a form mindctl cannot extend")
	} else {
		status, err := writeManagedFile(statusPath, codexStatusMarker, []byte(codexStatusScript), 0700)
		if err != nil {
			return nil, fmt.Errorf("write Codex status hook: %w", err)
		}

		if status == "" {
			notes = append(notes, fmt.Sprintf("left %s alone because mindctl did not write it, and skipped the Codex hooks", statusPath))
		} else {
			// The placeholder sits inside a single-quoted shell assignment.
			script := strings.Replace(codexDirectiveScript, "'__MINDCTL_BIN__'", shellQuote(command), 1)
			directive, err := writeManagedFile(directivePath, codexDirectiveMarker, []byte(script), 0700)
			if err != nil {
				return nil, fmt.Errorf("write Codex directive hook: %w", err)
			}

			registered := []string{statusPath}
			hooks := []codexHook{{"SessionStart", statusPath}, {"Stop", statusPath}}
			if directive == "" {
				notes = append(notes, fmt.Sprintf("left %s alone because mindctl did not write it", directivePath))
			} else {
				registered = append(registered, directivePath)
				hooks = append(hooks, codexHook{"UserPromptSubmit", directivePath})
			}

			if !cacheManagerEnabled("codex") {
				if _, err := removeManagedFile(cachePath, codexCacheMarker); err != nil {
					return nil, fmt.Errorf("remove Codex cache hook: %w", err)
				}
				notes = append(notes, "skipped mindctl-cache-manager")
			} else {
				cache, err := writeManagedFile(cachePath, codexCacheMarker, []byte(codexCacheScript), 0700)
				if err != nil {
					return nil, fmt.Errorf("write Codex cache hook: %w", err)
				}

				if cache == "" {
					notes = append(notes, fmt.Sprintf("left %s alone because mindctl did not write it", cachePath))
				} else {
					registered = append(registered, cachePath)
					hooks = append(hooks, codexHook{"Stop", cachePath}, codexHook{"UserPromptSubmit", cachePath})
				}
			}

			document.setTableKey("features", "hooks", "hooks = true", codexHooksFeatureMarker)
			document.addManagedHooks(hooks)
			notes = append(notes, fmt.Sprintf("registered hooks %s", strings.Join(registered, ", ")))
		}
	}

	skillCommand := command
	if strings.ContainsAny(command, " \t'\"$`\\") {
		skillCommand = shellQuote(command)
	}

	var installed []string
	for _, skill := range codexSkills {
		path := codexSkillPath(home, skill.Name)
		written, err := writeManagedFile(path, codexSkillMarker(skill.Name), renderCodexSkill(skill, skillCommand), 0600)
		if err != nil {
			return nil, fmt.Errorf("write Codex %s skill: %w", skill.Name, err)
		}

		if written == "" {
			notes = append(notes, fmt.Sprintf("left %s alone because mindctl did not write it", path))
			continue
		}
		installed = append(installed, "$"+skill.Name)
	}

	if len(installed) > 0 {
		notes = append(notes, "installed skills "+strings.Join(installed, ", "))
	}

	return notes, nil
}

// uninstallCodexHelpers removes the hook registrations, the settings lines
// setup added, and every helper file mindctl wrote. It reports whether
// anything changed.
func uninstallCodexHelpers(home string, document *codexDocument) (bool, error) {
	changed := document.removeManagedHooks(home)
	changed = document.removeManagedSettings() || changed

	paths := map[string]string{
		codexStatusPath(home):    codexStatusMarker,
		codexDirectivePath(home): codexDirectiveMarker,
		codexCachePath(home):     codexCacheMarker,
	}
	for _, skill := range codexSkills {
		paths[codexSkillPath(home, skill.Name)] = codexSkillMarker(skill.Name)
	}

	for path, marker := range paths {
		removed, err := removeManagedFile(path, marker)
		if err != nil {
			return changed, fmt.Errorf("remove %s: %w", path, err)
		}

		if removed && strings.HasSuffix(path, "SKILL.md") {
			// Leave the skill directory when the user added files to it.
			_ = os.Remove(filepath.Dir(path))
		}
		changed = removed || changed
	}

	return changed, nil
}

// hooksConflict reports whether the config defines hooks or features in a
// form that [[hooks.*]] tables or a features.hooks key would collide with.
func (d *codexDocument) hooksConflict() bool {
	return slices.ContainsFunc(d.lines[:d.topLevelEnd()], codexHooksConflict.MatchString) ||
		slices.ContainsFunc(d.lines, codexHooksTable.MatchString)
}

// setTableKey adds line, which assigns key in table, unless key is already set.
// It uses an existing [table] rather than adding a duplicate dotted key.
func (d *codexDocument) setTableKey(table, key, line, marker string) {
	dotted := regexp.MustCompile(`^\s*` + table + `\s*\.\s*` + key + `\s*=`)
	if slices.ContainsFunc(d.lines[:d.topLevelEnd()], dotted.MatchString) {
		return
	}

	header := regexp.MustCompile(`^\s*\[\s*` + table + `\s*\]\s*(#.*)?$`)
	start := slices.IndexFunc(d.lines, header.MatchString)
	if start < 0 {
		d.lines = slices.Insert(d.lines, 0, table+"."+line+"  "+marker)
		return
	}

	end := len(d.lines)
	if next := slices.IndexFunc(d.lines[start+1:], codexTableHeader.MatchString); next >= 0 {
		end = start + 1 + next
	}

	assigned := regexp.MustCompile(`^\s*` + key + `\s*=`)
	if slices.ContainsFunc(d.lines[start+1:end], assigned.MatchString) {
		return
	}

	d.lines = slices.Insert(d.lines, start+1, line+"  "+marker)
}

// addCacheSettings compacts earlier than Codex's default and shows context and
// usage limits in the status line. A value the user already set is kept.
func (d *codexDocument) addCacheSettings() {
	top := d.lines[:d.topLevelEnd()]
	inlineTUI := slices.ContainsFunc(top, codexInlineTUI.MatchString)
	if !slices.ContainsFunc(top, codexTopLevelCompact.MatchString) {
		d.lines = slices.Insert(d.lines, 0, codexAutoCompact+"  "+codexCacheSettingMarker)
	}

	if !inlineTUI {
		d.setTableKey("tui", "status_line", codexStatusLine, codexCacheSettingMarker)
	}
}

// removeManagedSettings deletes the settings lines that carry one of
// mindctl's markers and reports whether there were any.
func (d *codexDocument) removeManagedSettings() bool {
	before := len(d.lines)
	d.lines = slices.DeleteFunc(d.lines, func(line string) bool {
		trimmed := strings.TrimSpace(line)
		return strings.HasSuffix(trimmed, codexHooksFeatureMarker) || strings.HasSuffix(trimmed, codexCacheSettingMarker)
	})

	return len(d.lines) != before
}

// addManagedHooks appends the hook registrations between mindctl's markers.
func (d *codexDocument) addManagedHooks(hooks []codexHook) {
	block := []string{codexHooksBegin}
	for _, hook := range hooks {
		block = append(block,
			"[[hooks."+hook.event+"]]",
			"[[hooks."+hook.event+".hooks]]",
			`type = "command"`,
			"command = "+strconv.Quote(hook.command),
			"",
		)
	}

	block[len(block)-1] = codexHooksEnd
	if len(d.lines) > 0 {
		d.lines = append(d.lines, "")
	}
	d.lines = append(d.lines, block...)
}

// removeManagedHooks deletes the managed block markers and every hook group
// whose command is one of mindctl's helpers. Groups are found by command, not
// by the markers, because Codex drops comments when it rewrites config.toml.
func (d *codexDocument) removeManagedHooks(home string) bool {
	helpers := []string{codexStatusPath(home), codexDirectivePath(home), codexCachePath(home)}
	before := len(d.lines)
	d.lines = slices.DeleteFunc(d.lines, func(line string) bool {
		trimmed := strings.TrimSpace(line)
		return trimmed == codexHooksBegin || trimmed == codexHooksEnd
	})
	changed := len(d.lines) != before

	for index := 0; index < len(d.lines); index++ {
		match := codexHookGroupHeader.FindStringSubmatch(d.lines[index])
		if match == nil {
			continue
		}

		// A group runs until the next table header outside hooks.<event>.
		nested := "hooks." + match[1] + "."
		end := len(d.lines)
		for next := index + 1; next < len(d.lines); next++ {
			if !codexTableHeader.MatchString(d.lines[next]) {
				continue
			}

			header := strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(d.lines[next]), "[]")), "")
			if !strings.HasPrefix(header, nested) {
				end = next
				break
			}
		}

		if !slices.ContainsFunc(d.lines[index+1:end], func(line string) bool {
			command := codexHookCommand.FindStringSubmatch(line)
			return command != nil && slices.Contains(helpers, unquoteTOML(command[1]))
		}) {
			index = end - 1
			continue
		}

		// The group took its trailing blank line; drop the blank before it
		// when that would leave two in a row or one at the end.
		d.lines = slices.Delete(d.lines, index, end)
		if index > 0 && strings.TrimSpace(d.lines[index-1]) == "" && (index == len(d.lines) || strings.TrimSpace(d.lines[index]) == "") {
			d.lines = slices.Delete(d.lines, index-1, index)
			index--
		}
		changed = true
		index--
	}

	return changed
}

// unquoteTOML returns the value of a TOML basic or literal string.
func unquoteTOML(value string) string {
	if strings.HasPrefix(value, "'") {
		return strings.Trim(value, "'")
	}

	if unquoted, err := strconv.Unquote(value); err == nil {
		return unquoted
	}

	return value
}
