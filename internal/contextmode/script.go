package contextmode

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/storm-software/mindctl/internal/inference"
)

// scriptTool is the Codex tool that runs a JavaScript program. Current Codex
// models reach every other tool, the shell and MCP included, through it.
const scriptTool = "exec"

var (
	// bridgeCall matches a script that uses the bridge, or reads about it.
	bridgeCall = regexp.MustCompile(`ctx_(?:search|index|stats|purge|execute|batch|note|resume)`)
	// The next three match source whose literals were replaced by «index».
	toolsWord    = regexp.MustCompile(`\btools\b`)
	execCall     = regexp.MustCompile(`\btools\s*\.\s*exec_command\s*\(\s*\{([^{}]*)\}\s*\)`)
	scriptField  = regexp.MustCompile(`^(?:([A-Za-z_]+)|«(\d+)»)\s*:\s*(?:«(\d+)»|[\w.]+)$`)
	savedValue   = regexp.MustCompile(`\bload\b`)
	scriptStatus = regexp.MustCompile(`\AScript completed\n`)
	// truncation is what Codex puts before a result it cut in the middle.
	truncation = regexp.MustCompile(`\AWarning: truncated output \(original token count: \d+\)\nTotal output lines: \d+\n\n`)
)

func isScript(call inference.Item) bool {
	return call.Type == "custom_tool_call" && call.Name == scriptTool
}

// searchScript reports whether a script calls no tool but the shell, always
// with a command that is spelled out and that searchCommand accepts. Whatever
// such a script prints was found by those commands.
// ponytail: a scanner, not a parser. Computed commands, template expressions
// and regular expressions do not qualify; use a parser if they matter.
func searchScript(source string) bool {
	code, literals, ok := scanScript(source)
	if !ok || savedValue.MatchString(code) {
		return false
	}
	calls := execCall.FindAllStringSubmatch(code, -1)
	if len(calls) == 0 || len(calls) != len(toolsWord.FindAllString(code, -1)) {
		return false
	}
	literal := func(index string) string {
		i, _ := strconv.Atoi(index)
		return literals[i]
	}
	for _, call := range calls {
		found := false
		for field := range strings.SplitSeq(strings.TrimSuffix(strings.TrimSpace(call[1]), ","), ",") {
			match := scriptField.FindStringSubmatch(strings.TrimSpace(field))
			if match == nil {
				return false
			}
			name := match[1]
			if match[2] != "" {
				name = literal(match[2])
			}
			if name != "cmd" {
				continue
			}
			if match[3] == "" || !searchCommand(literal(match[3])) {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return true
}

// scanScript replaces each string literal with «index» and drops comments.
func scanScript(source string) (code string, literals []string, ok bool) {
	if strings.ContainsAny(source, "«»") {
		return "", nil, false
	}
	var out, literal strings.Builder
	quote := byte(0)
	for i := 0; i < len(source); i++ {
		c := source[i]
		switch {
		case quote == 0 && (c == '"' || c == '\'' || c == '`'):
			quote = c
		case quote == 0 && c == '/':
			// Anything but a comment may be a regular expression, whose quotes
			// would end up pairing with those of real strings.
			if !strings.HasPrefix(source[i:], "//") {
				return "", nil, false
			}
			end := strings.IndexByte(source[i:], '\n')
			if end < 0 {
				end = len(source) - i
			}
			i += end - 1
		case quote == 0 && c == '\\':
			return "", nil, false
		case quote == 0:
			out.WriteByte(c)
		case c == quote:
			out.WriteString("«" + strconv.Itoa(len(literals)) + "»")
			literals = append(literals, literal.String())
			literal.Reset()
			quote = 0
		case c == '\\':
			if i++; i == len(source) {
				return "", nil, false
			}
			switch source[i] {
			case 'n':
				literal.WriteByte('\n')
			case 't':
				literal.WriteByte('\t')
			case '\n':
			case '\\', '"', '\'', '`', '$', '/', '.', '|', '(', ')', '[', ']', '{', '}', '*', '+', '?', '^', '-', ' ':
				literal.WriteByte(source[i])
			default:
				return "", nil, false
			}
		case quote == '`' && strings.HasPrefix(source[i:], "${"), quote != '`' && c == '\n':
			return "", nil, false
		default:
			literal.WriteByte(c)
		}
	}
	return out.String(), literals, quote == 0
}

// reduceScript shortens every command result a script printed whole. Codex
// returns a status part followed by one part per text() call. Only the JSON
// object of a result has the exit code, so output printed alone is left as is.
func (s *Store) reduceScript(ctx, storeCtx context.Context, binding Binding, gate string, item inference.Item, metrics *Metrics) (json.RawMessage, bool, error) {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(item.Output, &parts) != nil || len(parts) < 2 {
		metrics.Skipped["structured"]++
		return nil, false, nil
	}
	if status, ok := textPart(parts[0]); !ok || !scriptStatus.MatchString(status) {
		metrics.Skipped["error"]++
		return nil, false, nil
	}
	changed := false
	for index, part := range parts[1:] {
		raw, ok := textPart(part)
		if !ok {
			metrics.Skipped["structured"]++
			continue
		}
		text, reason := commandOutput(raw)
		if reason != "" {
			metrics.Skipped[reason]++
			continue
		}
		replacement, ok, err := s.shorten(ctx, storeCtx, binding, gate, item.CallID, text, metrics)
		if err != nil {
			return nil, false, err
		}
		if ok {
			encoded, _ := json.Marshal(replacement)
			parts[index+1]["text"] = encoded
			changed = true
		}
	}
	if !changed {
		return nil, false, nil
	}
	output, err := json.Marshal(parts)
	return output, err == nil, nil
}

func textPart(part map[string]json.RawMessage) (text string, ok bool) {
	if len(part) != 2 || string(part["type"]) != `"input_text"` {
		return "", false
	}
	return text, json.Unmarshal(part["text"], &text) == nil
}

// commandOutput returns what a command printed, from the object exec_command
// returned for it.
func commandOutput(text string) (output, reason string) {
	notice := truncation.FindString(text)
	var result struct {
		Output    *string `json:"output"`
		ExitCode  *int    `json:"exit_code"`
		SessionID *int    `json:"session_id"`
	}
	if json.Unmarshal([]byte(text[len(notice):]), &result) != nil || result.Output == nil {
		return "", "structured"
	}
	if result.ExitCode == nil || *result.ExitCode != 0 || result.SessionID != nil {
		return "", "error"
	}
	return notice + *result.Output, ""
}
