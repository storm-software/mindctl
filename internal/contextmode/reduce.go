package contextmode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/storage"
)

// reduceTimeout bounds how long storing results may delay a model request.
const reduceTimeout = 2 * time.Second

// Metrics describe one reduction. They hold counts and reason codes only.
type Metrics struct {
	// TokensBefore estimates every eligible result, including those left
	// unchanged; TokensSaved is what the replacements removed from it.
	TokensBefore, TokensSaved int64
	Replaced                  int
	// Skipped counts tool results left unchanged, by reason code.
	Skipped map[string]int
	// Protected lists the Input positions later stages must not rewrite:
	// replacements, and everything the bridge returned.
	Protected []int
}

// readTools are the client tools whose results only report what was found, with
// an argument each one must have so an unrelated tool of that name is ignored.
// Read is absent because edits must match the file text exactly.
var readTools = map[string]string{"Grep": "pattern", "Glob": "pattern", "WebFetch": "url", "WebSearch": "query"}

// shellTools qualify per command; see searchCommand.
var shellTools = map[string]bool{"Bash": true, "shell": true, "shell_command": true, "exec_command": true}

var (
	bridgeTool = regexp.MustCompile(`(?:^|__)ctx_(?:search|index|stats|purge|execute|batch|note|resume)$`)
	// failedResult matches how clients begin the text of a failed or still
	// running call. Only Anthropic requests keep an explicit error flag.
	failedResult = regexp.MustCompile(`(?m)\A(?:<tool_use_error>|Error:)|^(?:Exit code:?|Process exited with code) -?[1-9]|^Process running with session ID`)
)

// Reduce replaces large, safely recoverable tool results in a provider request
// with a preview and a handle for the bridge the request is bound to. It never
// changes the caller's items. A result that cannot be stored is left intact;
// only cancellation of ctx is an error.
func (s *Store) Reduce(ctx context.Context, request inference.Request) (inference.Request, Metrics, error) {
	metrics := Metrics{Skipped: map[string]int{}}
	binding, bound := BindingFrom(ctx)
	gate := ""
	switch {
	case !bound:
		gate = "unbound"
	case !s.policy.Load().EnabledFor(binding.Scope.ClientID):
		gate = "disabled"
	case !canRetrieve(request, binding):
		gate = "no_retrieval"
	}

	calls, seen := map[string]inference.Item{}, map[string]int{}
	for _, item := range request.Input {
		switch {
		case strings.HasSuffix(item.Type, "_call_output"):
			seen["output:"+item.CallID]++
		case strings.HasSuffix(item.Type, "_call"):
			seen["call:"+item.CallID]++
			calls[item.CallID] = item
		}
	}

	storeCtx, cancel := context.WithTimeout(ctx, reduceTimeout)
	defer cancel()
	items := slices.Clone(request.Input)
	for index, item := range request.Input {
		if !strings.HasSuffix(item.Type, "_call_output") {
			continue
		}
		call := calls[item.CallID]
		script := isScript(call)
		if bridgeTool.MatchString(call.Name) || script && bridgeCall.MatchString(call.Input) {
			metrics.Protected = append(metrics.Protected, index)
			continue
		}
		if seen["call:"+item.CallID] != 1 || seen["output:"+item.CallID] != 1 {
			metrics.Skipped["ambiguous"]++
			continue
		}
		if script && !searchScript(call.Input) || !script && !reducibleCall(call) {
			metrics.Skipped["tool"]++
			continue
		}
		if script {
			output, replaced, err := s.reduceScript(ctx, storeCtx, binding, gate, item, &metrics)
			if err != nil {
				return inference.Request{}, Metrics{}, err
			}
			if replaced {
				items[index].Output = output
				metrics.Protected = append(metrics.Protected, index)
			}
			continue
		}
		text, reason := resultText(item)
		if reason != "" {
			metrics.Skipped[reason]++
			continue
		}
		replacement, ok, err := s.shorten(ctx, storeCtx, binding, gate, item.CallID, text, &metrics)
		if err != nil {
			return inference.Request{}, Metrics{}, err
		}
		if ok {
			items[index] = withResultText(item, replacement)
			metrics.Protected = append(metrics.Protected, index)
		}
	}
	request.Input = items
	return request, metrics, nil
}

// shorten stores one eligible text and returns what to send instead, or false
// when it must be sent in full. Only cancellation of ctx is an error.
func (s *Store) shorten(ctx, storeCtx context.Context, binding Binding, gate, callID, text string, metrics *Metrics) (string, bool, error) {
	if gate != "" {
		metrics.Skipped[gate]++
		return "", false, nil
	}
	tokens := inference.EstimateTokens(text)
	metrics.TokensBefore += tokens
	if tokens < s.policy.Load().limits.ThresholdTokens {
		metrics.Skipped["small"]++
		return "", false, nil
	}
	// Measure with a placeholder first, so nothing is stored in vain.
	if _, ok := s.replacement(strings.Repeat("x", len("ctx_")+26), binding, text, tokens); !ok {
		metrics.Skipped["budget"]++
		return "", false, nil
	}
	// ponytail: every request renews each result in its own transaction,
	// bounded by reduceTimeout; batch them if long sessions get near it.
	handle, err := s.Put(storeCtx, binding.Scope, Source{CallID: callID, Text: text})
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if err != nil {
		metrics.Skipped[storeReason(storeCtx, err)]++
		return "", false, nil
	}
	replacement, _ := s.replacement(handle, binding, text, tokens)
	metrics.TokensSaved += tokens - inference.EstimateTokens(replacement)
	metrics.Replaced++
	return replacement, true, nil
}

func storeReason(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return "timeout"
	case errors.Is(err, storage.ErrContextQuota):
		return "quota"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, ErrInvalid):
		return "invalid_text"
	}
	return "storage"
}

// canRetrieve reports whether the model may call the bridge's search tool.
func canRetrieve(request inference.Request, binding Binding) bool {
	if request.ToolChoice == "none" || request.AnthropicToolChoice != nil && request.AnthropicToolChoice.Type == "none" {
		return false
	}
	tool := binding.SearchTool
	if binding.Scripted {
		tool = scriptTool
	}
	var offers func([]inference.Tool) bool
	offers = func(tools []inference.Tool) bool {
		return slices.ContainsFunc(tools, func(t inference.Tool) bool { return t.Name == tool || offers(t.Tools) })
	}
	return offers(request.Tools) || slices.ContainsFunc(request.Input, func(item inference.Item) bool {
		return item.Type == "additional_tools" && offers(item.Tools)
	})
}

func reducibleCall(call inference.Item) bool {
	if call.Type != "function_call" || call.Namespace != "" {
		return false
	}
	// Responses arguments are a JSON string holding an object; Messages
	// arguments are the object.
	raw := []byte(call.Arguments)
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		raw = []byte(encoded)
	}
	var arguments map[string]any
	if json.Unmarshal(raw, &arguments) != nil {
		return false
	}
	if name, ok := readTools[call.Name]; ok {
		value, _ := arguments[name].(string)
		return value != ""
	}
	if !shellTools[call.Name] {
		return false
	}
	command := arguments["command"]
	if command == nil {
		command = arguments["cmd"]
	}
	if argv, ok := command.([]any); ok {
		// Codex wraps commands as [shell, -lc, command].
		if len(argv) != 3 || argv[1] != "-lc" && argv[1] != "-c" {
			return false
		}
		command = argv[2]
	}
	text, _ := command.(string)
	return searchCommand(text)
}

var (
	// searchPrograms print what they find. An empty list allows any arguments,
	// otherwise the first argument must be listed. Commands that print file
	// contents, such as cat, sed and git diff, are absent because the agent may
	// go on to edit that exact text.
	// ponytail: a fixed list; wrappers such as `npx` or `git -C` do not qualify.
	searchPrograms = map[string][]string{
		"rg": nil, "grep": nil, "find": nil, "fd": nil, "ls": nil, "tree": nil, "du": nil, "ps": nil, "journalctl": nil, "pytest": nil,
		"git":     {"log", "status", "ls-files", "grep", "shortlog"},
		"go":      {"test", "vet", "list"},
		"cargo":   {"test", "check", "clippy", "tree"},
		"npm":     {"test", "ls", "outdated", "audit"},
		"pnpm":    {"test", "ls", "list", "outdated", "audit"},
		"yarn":    {"test", "list", "outdated", "audit"},
		"docker":  {"ps", "logs", "images"},
		"kubectl": {"get", "describe", "logs"},
	}
	filterPrograms = map[string]bool{"grep": true, "rg": true, "head": true, "tail": true, "sort": true, "uniq": true, "wc": true, "cut": true, "tr": true}
	findActions    = regexp.MustCompile(`^-(?:exec|execdir|ok|okdir|delete|fprint.*|fls)$|^(?:-x|-X|--exec.*)$`)
	assignment     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// searchCommand reports whether every part of a shell command is a known
// search, listing, log or test program, or a filter of one. Anything it cannot
// parse, such as substitution or redirection to a file, does not qualify.
func searchCommand(command string) bool {
	command = strings.NewReplacer("2>&1", " ", "2>/dev/null", " ").Replace(command)
	var words []string
	var word strings.Builder
	inWord, piped, found := false, false, false
	quote := byte(0)
	endWord := func() {
		if inWord {
			words = append(words, word.String())
		}
		word.Reset()
		inWord = false
	}
	endCommand := func(pipe bool) bool {
		endWord()
		args := words
		words = nil
		for len(args) > 0 && assignment.MatchString(args[0]) {
			args = args[1:]
		}
		wasPiped := piped
		piped = pipe
		if len(args) == 0 {
			return !wasPiped && !pipe
		}
		if wasPiped {
			return filterPrograms[args[0]]
		}
		if args[0] == "cd" {
			return !pipe
		}
		subcommands, ok := searchPrograms[args[0]]
		if !ok || subcommands != nil && (len(args) < 2 || !slices.Contains(subcommands, args[1])) {
			return false
		}
		if (args[0] == "find" || args[0] == "fd") && slices.ContainsFunc(args, findActions.MatchString) {
			return false
		}
		found = true
		return true
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		if quote != 0 {
			switch {
			case c == quote:
				quote = 0
			case quote == '"' && (c == '`' || c == '$' && strings.HasPrefix(command[i:], "$(")):
				return false
			case quote == '"' && c == '\\' && i+1 < len(command):
				i++
				word.WriteByte(command[i])
			default:
				word.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote, inWord = c, true
		case ' ', '\t':
			endWord()
		case '\\':
			if i+1 == len(command) {
				return false
			}
			i++
			if command[i] != '\n' {
				word.WriteByte(command[i])
				inWord = true
			}
		case ';', '\n':
			if !endCommand(false) {
				return false
			}
		case '&', '|':
			double := i+1 < len(command) && command[i+1] == c
			if c == '&' && !double || !endCommand(c == '|' && !double) {
				return false
			}
			if double {
				i++
			}
		case '`', '<', '>', '(', ')', '{', '}', '#', '!':
			return false
		case '$':
			if strings.HasPrefix(command[i:], "$(") {
				return false
			}
			fallthrough
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	return quote == 0 && endCommand(false) && found
}

// resultText returns the plain text of a tool result, or the reason it must be
// left alone.
func resultText(item inference.Item) (text, reason string) {
	if item.Text != "" || len(item.Content) != 0 || len(item.ImageURL) != 0 || len(item.Summary) != 0 || len(item.EncryptedContent) != 0 {
		return "", "structured"
	}
	if json.Unmarshal(item.Output, &text) != nil {
		return "", "structured"
	}
	if len(item.ProviderData) != 0 {
		if _, reason := replaceNative(item.ProviderData, text, ""); reason != "" {
			return "", reason
		}
	}
	// Older Codex versions wrap output and exit code in a JSON object.
	if strings.HasPrefix(text, `{"output":`) {
		return "", "structured"
	}
	if failedResult.MatchString(text[:min(len(text), 512)]) {
		return "", "error"
	}
	return text, ""
}

func withResultText(item inference.Item, replacement string) inference.Item {
	if len(item.ProviderData) != 0 {
		var original string
		_ = json.Unmarshal(item.Output, &original)
		item.ProviderData, _ = replaceNative(item.ProviderData, original, replacement)
	}
	item.Output, _ = json.Marshal(replacement)
	return item
}

// replaceNative swaps the text inside the verbatim tool_result block that the
// Anthropic adapter resends. Claude Code flags most results and moves its cache
// breakpoint every turn, so leaving these alone would alternate one result
// between full and replaced text and defeat the prompt cache.
func replaceNative(raw json.RawMessage, original, replacement string) (json.RawMessage, string) {
	var data, block map[string]json.RawMessage
	if json.Unmarshal(raw, &data) != nil || json.Unmarshal(data["anthropic_content_block"], &block) != nil || string(block["type"]) != `"tool_result"` {
		return nil, "native"
	}
	for name, value := range block {
		switch name {
		case "type", "tool_use_id", "content", "cache_control":
		case "is_error":
			if string(value) != "false" {
				return nil, "error"
			}
		default:
			return nil, "native"
		}
	}
	var text string
	if json.Unmarshal(block["content"], &text) != nil {
		var parts []map[string]json.RawMessage
		if json.Unmarshal(block["content"], &parts) != nil {
			return nil, "native"
		}
		for _, part := range parts {
			var partText string
			if len(part) != 2 || string(part["type"]) != `"text"` || json.Unmarshal(part["text"], &partText) != nil {
				return nil, "native"
			}
			text += partText
		}
	}
	if text != original {
		return nil, "native"
	}
	block["content"], _ = json.Marshal(replacement)
	data["anthropic_content_block"], _ = json.Marshal(block)
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, "native"
	}
	return encoded, ""
}

// replacement renders the preview, or reports that the token budget has no room
// for the instructions. The same handle and text always render identically so
// the provider's prompt cache keeps matching.
func (s *Store) replacement(handle string, binding Binding, text string, tokens int64) (string, bool) {
	before, after := binding.SearchTool+" ", ""
	if binding.Scripted {
		before, after = "text(await tools."+binding.SearchTool+"(", "))"
	}
	lines := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
	header := func(omitted int64) string {
		return fmt.Sprintf("[Mindctl stored this tool result outside the prompt. About %d of %d tokens (%d lines) are omitted below; retrieve them before relying on them.\n"+
			"Search: %s{\"source\":\"%s\",\"queries\":[\"text to find\"]}%s\n"+
			"Exact lines: %s{\"source\":\"%s\",\"start_line\":1,\"end_line\":40}%s]\n", omitted, tokens, lines, before, handle, after, before, handle, after)
	}
	const gap = "\n[...]\n"
	room := int(s.policy.Load().limits.ReplacementTokens)*runesPerToken - utf8.RuneCountInString(header(tokens)) - len(gap)
	if room < 0 {
		return "", false
	}
	head, tail := edge(text, room/2, false), edge(text, room/2, true)
	return header(tokens-inference.EstimateTokens(head+tail)) + head + gap + tail, true
}

// Excerpt returns text, or its start and end when it is over limit runes.
func Excerpt(text string, limit int) (excerpt string, cut bool) {
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	return edge(text, limit/2, false) + "\n[...]\n" + edge(text, limit/2, true), true
}

// edge returns at most limit runes from the start or end of text, cut at a line
// boundary unless that would lose more than half of them.
func edge(text string, limit int, end bool) string {
	size := 0
	for range limit {
		var width int
		if end {
			_, width = utf8.DecodeLastRuneInString(text[:len(text)-size])
		} else {
			_, width = utf8.DecodeRuneInString(text[size:])
		}
		size += width
	}
	if end {
		part := text[len(text)-size:]
		if i := strings.IndexByte(part, '\n'); i >= 0 && i < len(part)/2 {
			part = part[i+1:]
		}
		return part
	}
	part := text[:size]
	if i := strings.LastIndexByte(part, '\n'); i > len(part)/2 {
		part = part[:i]
	}
	return part
}
