package contextmode

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/inference"
)

func scriptCall(id, source string) inference.Item {
	return inference.Item{Type: "custom_tool_call", CallID: id, Name: "exec", Input: source}
}

func scriptResult(id, status string, texts ...string) inference.Item {
	parts := []map[string]string{{"type": "input_text", "text": status + "\nWall time 0.1 seconds\nOutput:\n"}}
	for _, text := range texts {
		parts = append(parts, map[string]string{"type": "input_text", "text": text})
	}
	output, _ := json.Marshal(parts)
	return inference.Item{Type: "custom_tool_call_output", CallID: id, Output: output}
}

func commandResult(text, fields string) string {
	output, _ := json.Marshal(text)
	return `{"chunk_id":"a1","wall_time_seconds":0.1,` + fields + `"output":` + string(output) + `}`
}

func scriptTexts(t *testing.T, item inference.Item) (texts []string) {
	t.Helper()
	var parts []struct{ Type, Text string }
	if err := json.Unmarshal(item.Output, &parts); err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		texts = append(texts, part.Text)
	}
	return texts
}

const scriptedTool = "mcp__mindctl_context_manager__ctx_search"

// scriptRequest offers tools the way Codex does: inside the input.
func scriptRequest(items ...inference.Item) inference.Request {
	tools := inference.Item{Type: "additional_tools", Tools: []inference.Tool{{Type: "namespace", Name: "functions", Tools: []inference.Tool{{Type: "custom", Name: "exec"}}}}}
	return inference.Request{Input: append([]inference.Item{tools}, items...)}
}

func scripted() context.Context {
	return WithBinding(context.Background(), Binding{Scope: owner, SearchTool: scriptedTool, Scripted: true})
}

func TestReduceShortensScriptResults(t *testing.T) {
	store, _, _ := openStore(t, config.ContextManagerConfig{})
	long, small := longResult("test"), commandResult("two matches", `"exit_code":0,`)
	const notice = "Warning: truncated output (original token count: 11250)\nTotal output lines: 1\n\n"
	request := scriptRequest(
		scriptCall("a", "text(await tools.exec_command({cmd:\"npm test\"}))\n"),
		scriptCall("b", `const r = await Promise.all([tools.exec_command({cmd:"rg a"}), tools.exec_command({cmd:"rg b"})]); r.forEach(text)`),
		scriptCall("c", `text(await tools.exec_command({cmd:"git log"}))`),
		scriptCall("d", `text(await tools.`+scriptedTool+`({source:"ctx_A"}))`),
		scriptResult("a", "Script completed", commandResult(long, `"exit_code":0,`)),
		scriptResult("b", "Script completed", small, commandResult(long+"b", `"exit_code":0,`)),
		scriptResult("c", "Script completed", notice+commandResult(long+"c", `"exit_code":0,`)),
		scriptResult("d", "Script completed", long),
	)
	before, _ := json.Marshal(request)
	reduced, metrics, err := store.Reduce(scripted(), request)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal(request); string(after) != string(before) {
		t.Fatal("caller's request changed")
	}
	if metrics.Replaced != 3 || metrics.Skipped["small"] != 1 || !slices.Equal(metrics.Protected, []int{5, 6, 7, 8}) || metrics.TokensSaved < 3*2048 {
		t.Fatalf("metrics = %+v", metrics)
	}
	a, b, c := scriptTexts(t, reduced.Input[5]), scriptTexts(t, reduced.Input[6]), scriptTexts(t, reduced.Input[7])
	if !strings.HasPrefix(a[0], "Script completed") || b[1] != small || !strings.Contains(c[1], notice+"test line 1 of") {
		t.Fatalf("parts = %q %q %q", a, b, c)
	}
	for _, text := range []string{a[1], b[2], c[1]} {
		handle := handlePattern.FindString(text)
		if strings.Contains(text, "SENTINEL") || !strings.Contains(text, `text(await tools.`+scriptedTool+`({"source":"`+handle+`","queries":["text to find"]}))`) {
			t.Fatalf("replacement = %s", text)
		}
		// The stored text is what the command printed, line by line.
		page, err := store.Search(context.Background(), owner, Query{Handle: handle, Queries: []string{"SENTINEL-in-the-middle"}})
		if err != nil || !strings.Contains(page.Snippets[0].Text, "\nhéllo SENTINEL-in-the-middle 世界\n") {
			t.Fatalf("sentinel not recovered: %+v %v", page, err)
		}
	}
	again, _, err := store.Reduce(scripted(), request)
	if err != nil || !reflect.DeepEqual(again.Input, reduced.Input) || sourceCount(t, store) != 3 {
		t.Fatalf("replay changed the request or stored more: %v", err)
	}
}

func TestReduceLeavesOtherScriptResultsIntact(t *testing.T) {
	long := longResult("data")
	good := commandResult(long, `"exit_code":0,`)
	grep := scriptCall("a", `text(await tools.exec_command({cmd:"grep x y"}))`)
	image := scriptResult("a", "Script completed")
	image.Output = json.RawMessage(`[{"type":"input_text","text":"Script completed\n"},{"type":"input_image","image_url":"y"}]`)
	for _, test := range []struct {
		name, reason string
		items        []inference.Item
	}{
		{"file read", "tool", []inference.Item{scriptCall("a", `text(await tools.exec_command({cmd:"cat x"}))`), scriptResult("a", "Script completed", good)}},
		{"other custom tool", "tool", []inference.Item{{Type: "custom_tool_call", CallID: "a", Name: "apply_patch", Input: grep.Input}, scriptResult("a", "Script completed", good)}},
		{"failed command", "error", []inference.Item{grep, scriptResult("a", "Script completed", commandResult(long, `"exit_code":1,`))}},
		{"running command", "error", []inference.Item{grep, scriptResult("a", "Script completed", commandResult(long, `"session_id":7,`))}},
		{"failed script", "error", []inference.Item{grep, scriptResult("a", "Script failed", good)}},
		{"running script", "error", []inference.Item{grep, scriptResult("a", "Script running with cell ID 3", good)}},
		{"no exit code", "structured", []inference.Item{grep, scriptResult("a", "Script completed", long)}},
		{"image", "structured", []inference.Item{grep, image}},
		{"plain string", "structured", []inference.Item{grep, {Type: "custom_tool_call_output", CallID: "a", Output: toolResult("a", long).Output}}},
		{"notified", "ambiguous", []inference.Item{grep, scriptResult("a", "Script completed", good), scriptResult("a", "Script completed", good)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _, _ := openStore(t, config.ContextManagerConfig{})
			request := scriptRequest(test.items...)
			reduced, metrics, err := store.Reduce(scripted(), request)
			if err != nil || !reflect.DeepEqual(reduced.Input, request.Input) || metrics.TokensSaved != 0 || metrics.Skipped[test.reason] == 0 || sourceCount(t, store) != 0 {
				t.Fatalf("metrics = %+v sources = %d err = %v", metrics, sourceCount(t, store), err)
			}
		})
	}

	// Without exec the model could not run the retrieval call.
	store, _, _ := openStore(t, config.ContextManagerConfig{})
	_, metrics, err := store.Reduce(scripted(), inference.Request{Input: []inference.Item{grep, scriptResult("a", "Script completed", good)}})
	if err != nil || metrics.Skipped["no_retrieval"] != 1 || metrics.Replaced != 0 {
		t.Fatalf("metrics = %+v err = %v", metrics, err)
	}
}

func TestSearchScript(t *testing.T) {
	for source, want := range map[string]bool{
		`text(await tools.exec_command({cmd:"npm test"}))`:                                                         true,
		`text(await tools.exec_command({"cmd":"npm test","yield_time_ms":1000,max_output_tokens:9,}));`:            true,
		"// @exec: {\"yield_time_ms\": 1}\ntext(await tools.exec_command({ workdir: '/x', cmd: `rg 'a b' src` }))": true,
		`const r=await tools.exec_command({cmd:"grep -E \"a|b\" x"});text(r)`:                                      true,
		`text(await tools.exec_command({cmd:"rg tools"}))`:                                                         true,
		"/\"/.test(x);tools.apply_patch('x')\ntext(await tools.exec_command({cmd:'rg x'}))":                        false,
		`text(await tools.exec_command({workdir:"/x"}))`:                                                           false,
		`text("no command")`:                                                                            false,
		`text(await tools.exec_command({cmd:"cat x"}))`:                                                 false,
		`text(await tools.exec_command({cmd:"npm test > /tmp/x"}))`:                                     false,
		`text(await tools.exec_command({cmd:"rg x"}));text(await tools.exec_command({cmd:"cat x"}))`:    false,
		`text(await tools.exec_command({cmd:"rg x"}));text(await tools.apply_patch("x"))`:               false,
		`text(await tools.exec_command({cmd:"rg x"}));const t=tools;text(await t.apply_patch("x"))`:     false,
		`text(await tools.exec_command({cmd:"rg x"}));text(await tools["write_stdin"]({session_id:1}))`: false,
		`text(await tools.exec_command({cmd:"rg x"}));text(load("file"))`:                               false,
		`const cmd="rg x";text(await tools.exec_command({cmd}))`:                                        false,
		`text(await tools.exec_command({cmd:name}))`:                                                    false,
		`text(await tools.exec_command({cmd:"rg "+name}))`:                                              false,
		`text(await tools.exec_command({cmd:"rg x",...more}))`:                                          false,
		`text(await tools.exec_command({cmd:"rg x","cmd":"cat x"}))`:                                    false,
		"text(await tools.exec_command({cmd:`rg ${name}`}))":                                            false,
		`/"/.test(x);tools.apply_patch("x");text(await tools.exec_command({cmd:"rg x"}))`:               false,
		`text(await tools.exec_command({cmd:"rg \u0078"}))`:                                             false,
		`text(await tools.exec_command({cmd:"rg x"}));\u0074ools.apply_patch("x")`:                      false,
		`text(await tools.exec_command({cmd:«0»}));"rg x"`:                                              false,
		`text(await tools.exec_command({cmd:"rg x`:                                                      false,
	} {
		if got := searchScript(source); got != want {
			t.Errorf("searchScript(%s) = %v", source, got)
		}
	}
}
