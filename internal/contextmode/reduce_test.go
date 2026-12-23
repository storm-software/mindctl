package contextmode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/inference"
)

const searchTool = "mcp__plugin_mindctl-context-manager_ctx__ctx_search"

func longResult(prefix string) string {
	var text strings.Builder
	for line := 1; line <= 600; line++ {
		if line == 300 {
			text.WriteString("héllo SENTINEL-in-the-middle 世界\n")
			continue
		}
		fmt.Fprintf(&text, "%s line %d of the result\n", prefix, line)
	}
	return text.String()
}

func toolCall(id, name, arguments string) inference.Item {
	return inference.Item{Type: "function_call", CallID: id, Name: name, Arguments: json.RawMessage(arguments)}
}

func toolResult(id, text string) inference.Item {
	output, _ := json.Marshal(text)
	return inference.Item{Type: "function_call_output", CallID: id, Output: output}
}

func nativeResult(id, text, fields string) inference.Item {
	item := toolResult(id, text)
	item.ContinuationProvider = "anthropic"
	item.ProviderData = json.RawMessage(`{"anthropic_content_block":{"type":"tool_result","tool_use_id":"` + id + `","content":` + string(item.Output) + fields + `}}`)
	return item
}

func searchRequest(items ...inference.Item) inference.Request {
	return inference.Request{Tools: []inference.Tool{{Type: "function", Name: searchTool}}, Input: items}
}

func bound(scope Scope) context.Context {
	return WithBinding(context.Background(), Binding{Scope: scope, SearchTool: searchTool})
}

func outputText(t *testing.T, item inference.Item) string {
	t.Helper()
	var text string
	if err := json.Unmarshal(item.Output, &text); err != nil {
		t.Fatal(err)
	}
	return text
}

func sourceCount(t *testing.T, store *Store) (count int) {
	t.Helper()
	if err := store.db.SQL().QueryRow("SELECT count(*) FROM context_sources").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

var handlePattern = regexp.MustCompile(`ctx_[A-Z2-7]{26}`)

func TestReduceReplacesEligibleResultsRecoverably(t *testing.T) {
	store, _, _ := openStore(t, config.ContextManagerConfig{})
	text := longResult("grep")
	request := searchRequest(
		toolCall("a", "Grep", `{"pattern":"x"}`),
		toolCall("b", "exec_command", `"{\"cmd\":\"go test ./... 2>&1 | tail -500\"}"`),
		toolCall("c", "Bash", `{"command":"rg x"}`),
		toolCall("s", searchTool, `{}`),
		toolResult("a", text), toolResult("b", "Process exited with code 0\n"+text),
		nativeResult("c", text, `,"is_error":false,"cache_control":{"type":"ephemeral"}`),
		toolResult("s", text),
	)
	before, _ := json.Marshal(request)
	reduced, metrics, err := store.Reduce(bound(owner), request)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal(request); string(after) != string(before) {
		t.Fatal("caller's request changed")
	}
	if metrics.Replaced != 3 || !slices.Equal(metrics.Protected, []int{4, 5, 6, 7}) {
		t.Fatalf("metrics = %+v", metrics)
	}
	var saved, total int64
	for _, index := range []int{4, 5, 6} {
		original, replaced := outputText(t, request.Input[index]), outputText(t, reduced.Input[index])
		total += inference.EstimateTokens(original)
		saved += inference.EstimateTokens(original) - inference.EstimateTokens(replaced)
		if inference.EstimateTokens(replaced) > 256 || strings.Contains(replaced, "SENTINEL") || !strings.Contains(replaced, searchTool) ||
			!strings.Contains(replaced, "line 1 of") || !strings.Contains(replaced, "line 600 of") {
			t.Fatalf("replacement %d = %s", index, replaced)
		}
		handle := handlePattern.FindString(replaced)
		page, err := store.Search(context.Background(), owner, Query{Handle: handle, Queries: []string{"SENTINEL-in-the-middle"}})
		if err != nil || !strings.Contains(page.Snippets[0].Text, "héllo SENTINEL-in-the-middle 世界") {
			t.Fatalf("sentinel not recovered: %+v %v", page, err)
		}
	}
	if metrics.TokensBefore != total || metrics.TokensSaved != saved {
		t.Fatalf("metrics = %+v, want %d of %d", metrics, saved, total)
	}
	native := string(reduced.Input[6].ProviderData)
	if strings.Contains(native, "line 200 of") || !strings.Contains(native, handlePattern.FindString(outputText(t, reduced.Input[6]))) ||
		!strings.Contains(native, `"cache_control":{"type":"ephemeral"}`) || !strings.Contains(native, `"tool_use_id":"c"`) {
		t.Fatalf("native = %s", native)
	}
	// Replays render identically and store nothing new. The native result
	// keeps its text when the client moves its cache breakpoint.
	request.Input[6] = nativeResult("c", text, `,"is_error":false`)
	again, _, err := store.Reduce(bound(owner), request)
	if err != nil || sourceCount(t, store) != 3 {
		t.Fatalf("sources = %d err = %v", sourceCount(t, store), err)
	}
	for index := range reduced.Input {
		if string(again.Input[index].Output) != string(reduced.Input[index].Output) {
			t.Fatalf("replay changed item %d", index)
		}
	}
}

func TestReduceLeavesOtherResultsIntact(t *testing.T) {
	long := longResult("data")
	grep := toolCall("a", "Grep", `{"pattern":"x"}`)
	array := toolResult("a", "")
	array.Output = json.RawMessage(`[{"type":"input_text","text":"x"},{"type":"input_image","image_url":"y"}]`)
	signed := nativeResult("a", long, "")
	signed.ProviderData = json.RawMessage(`{"signature":"opaque"}`)
	mismatched := nativeResult("a", long, "")
	mismatched.Output = toolResult("a", long+"changed").Output
	encrypted := toolResult("a", long)
	encrypted.EncryptedContent = json.RawMessage(`"opaque"`)
	for _, test := range []struct {
		name, reason string
		items        []inference.Item
	}{
		{"small", "small", []inference.Item{grep, toolResult("a", "short")}},
		{"file read", "tool", []inference.Item{toolCall("a", "Read", `{"file_path":"/x"}`), toolResult("a", long)}},
		{"shell file read", "tool", []inference.Item{toolCall("a", "Bash", `{"command":"cat x"}`), toolResult("a", long)}},
		{"familiar name, other tool", "tool", []inference.Item{toolCall("a", "Grep", `{"text":"x"}`), toolResult("a", long)}},
		{"other MCP server", "tool", []inference.Item{toolCall("a", "mcp__db__Grep", `{"pattern":"x"}`), toolResult("a", long)}},
		{"no matching call", "ambiguous", []inference.Item{toolResult("a", long)}},
		{"repeated call ID", "ambiguous", []inference.Item{grep, grep, toolResult("a", long)}},
		{"repeated result", "ambiguous", []inference.Item{grep, toolResult("a", long), toolResult("a", long)}},
		{"flagged error", "error", []inference.Item{grep, nativeResult("a", long, `,"is_error":true`)}},
		{"claude error text", "error", []inference.Item{grep, toolResult("a", "Exit code 1\n"+long)}},
		{"codex error text", "error", []inference.Item{grep, toolResult("a", "Chunk ID: x\nProcess exited with code 2\n"+long)}},
		{"still running", "error", []inference.Item{grep, toolResult("a", "Chunk ID: x\nProcess running with session ID 7\n"+long)}},
		{"mixed image and text", "structured", []inference.Item{grep, array}},
		{"encrypted", "structured", []inference.Item{grep, encrypted}},
		{"codex JSON wrapper", "structured", []inference.Item{grep, toolResult("a", `{"output":"`+long+`"}`)}},
		{"opaque native data", "native", []inference.Item{grep, signed}},
		{"native duplicate differs", "native", []inference.Item{grep, mismatched}},
		{"unknown native field", "native", []inference.Item{grep, nativeResult("a", long, `,"new_field":1`)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _, _ := openStore(t, config.ContextManagerConfig{})
			reduced, metrics, err := store.Reduce(bound(owner), searchRequest(test.items...))
			if err != nil || !reflect.DeepEqual(reduced.Input, test.items) || metrics.TokensSaved != 0 || metrics.Skipped[test.reason] == 0 || sourceCount(t, store) != 0 {
				t.Fatalf("metrics = %+v sources = %d err = %v", metrics, sourceCount(t, store), err)
			}
		})
	}
}

func TestReduceNeedsPolicyRetrievalAndStorage(t *testing.T) {
	limit := func(value int64) *int64 { return &value }
	off := false
	items := []inference.Item{toolCall("a", "Grep", `{"pattern":"x"}`), toolResult("a", longResult("grep"))}
	noTool, forbidden := searchRequest(items...), searchRequest(items...)
	noTool.Tools = nil
	forbidden.AnthropicToolChoice = &inference.NativeToolChoice{Type: "none"}
	other := owner
	other.ClientID = "other"
	disabled := config.ContextManagerConfig{DisabledClients: []string{owner.ClientID}}
	for _, test := range []struct {
		name, reason string
		cfg          config.ContextManagerConfig
		ctx          context.Context
		request      inference.Request
		eligible     bool
	}{
		{"no bridge", "unbound", config.ContextManagerConfig{}, context.Background(), searchRequest(items...), false},
		{"search tool missing", "no_retrieval", config.ContextManagerConfig{}, bound(owner), noTool, false},
		{"tools forbidden", "no_retrieval", config.ContextManagerConfig{}, bound(owner), forbidden, false},
		{"disabled globally", "disabled", config.ContextManagerConfig{Enabled: &off}, bound(owner), searchRequest(items...), false},
		{"disabled client", "disabled", disabled, bound(owner), searchRequest(items...), false},
		{"quota", "quota", config.ContextManagerConfig{MaxSessionBytes: limit(10)}, bound(owner), searchRequest(items...), true},
		{"too large", "too_large", config.ContextManagerConfig{MaxSourceBytes: limit(10)}, bound(owner), searchRequest(items...), true},
		{"no room for instructions", "budget", config.ContextManagerConfig{ReplacementTokens: limit(20)}, bound(owner), searchRequest(items...), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _, _ := openStore(t, test.cfg)
			reduced, metrics, err := store.Reduce(test.ctx, test.request)
			if err != nil || !reflect.DeepEqual(reduced.Input, items) || metrics.TokensSaved != 0 || metrics.Skipped[test.reason] != 1 ||
				metrics.TokensBefore > 0 != test.eligible || sourceCount(t, store) != 0 {
				t.Fatalf("metrics = %+v err = %v", metrics, err)
			}
		})
	}

	store, _, _ := openStore(t, disabled)
	if _, metrics, err := store.Reduce(bound(other), searchRequest(items...)); err != nil || metrics.Replaced != 1 {
		t.Fatalf("second client metrics = %+v err = %v", metrics, err)
	}
	cancelled, cancel := context.WithCancel(bound(owner))
	cancel()
	store, _, _ = openStore(t, config.ContextManagerConfig{})
	if _, _, err := store.Reduce(cancelled, searchRequest(items...)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled err = %v", err)
	}
	_ = store.db.Close()
	if reduced, metrics, err := store.Reduce(bound(owner), searchRequest(items...)); err != nil || metrics.Skipped["storage"] != 1 || !reflect.DeepEqual(reduced.Input, items) {
		t.Fatalf("closed storage metrics = %+v err = %v", metrics, err)
	}
}

func TestSearchCommand(t *testing.T) {
	for command, want := range map[string]bool{
		`rg -n "a|b && c" src`:                          true,
		`cd /repo && go test ./... 2>&1 | tail -50`:     true,
		`FOO=1 git log --oneline; ls -la`:               true,
		"rg foo \\\n  src":                              true,
		`find . -name '*.go' 2>/dev/null | sort | head`: true,
		`grep "cost: $5" x`:                             true,
		``:                                              false,
		`cd /repo`:                                      false,
		`cat x`:                                         false,
		`rg foo; cat x`:                                 false,
		`rg foo && sed -n 1,20p x`:                      false,
		`git diff`:                                      false,
		`git`:                                           false,
		`head -20 x`:                                    false,
		`rg -l foo | xargs cat`:                         false,
		`find . -exec cat {} +`:                         false,
		`find . -delete`:                                false,
		`fd -e go -x cat`:                               false,
		`rg "$(cat x)"`:                                 false,
		"rg `cat x`":                                    false,
		"rg \"`cat x`\"":                                false,
		`rg foo > out`:                                  false,
		`rg foo & cat x`:                                false,
		`rg foo <(cat x)`:                               false,
		`(cat x)`:                                       false,
		`rg "unterminated`:                              false,
		`rg foo |`:                                      false,
		`rg foo || cat x`:                               false,
		"rg foo\ncat x":                                 false,
	} {
		if got := searchCommand(command); got != want {
			t.Errorf("searchCommand(%q) = %v", command, got)
		}
	}
}
