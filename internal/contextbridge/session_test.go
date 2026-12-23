package contextbridge

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contextmode"
)

func openLocal(t *testing.T, home, workspace, session string) *Local {
	t.Helper()
	local, err := OpenLocal(context.Background(), home, bytes.Repeat([]byte("k"), 26), workspace, session, config.ContextManagerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return local
}

func note(t *testing.T, local *Local, kind, text string) string {
	t.Helper()
	id, err := local.Note(context.Background(), kind, text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func summary(t *testing.T, local *Local) string {
	t.Helper()
	text, err := local.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestNotesSurviveRestartsAndStayInTheirProject(t *testing.T) {
	home, ctx := t.TempDir(), context.Background()
	if err := os.Mkdir(filepath.Join(home, ".mindctl"), 0700); err != nil {
		t.Fatal(err)
	}
	first, other := openLocal(t, home, "one", "a"), openLocal(t, home, "two", "b")
	if got := summary(t, first); got != "" {
		t.Fatalf("empty summary = %q", got)
	}
	task := note(t, first, "task", "fix the parser")
	note(t, first, "decision", "keep the old format")
	note(t, first, "path", "parser.go")
	note(t, first, "path", "parser.go")
	note(t, other, "task", "unrelated-project")
	output, err := first.Put(ctx, first.Output, contextmode.Source{Text: "command-output"})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(ctx); err != nil {
		t.Fatal(err)
	}

	restarted := openLocal(t, home, "one", "c")
	got := summary(t, restarted)
	if !strings.HasPrefix(got, "Open tasks:\n- fix the parser ["+task+"]\nDecisions:\n- keep the old format [") || strings.Count(got, "parser.go") != 1 || strings.Contains(got, "unrelated") {
		t.Fatalf("summary = %q", got)
	}
	// Output belonged to the finished process.
	again := openLocal(t, home, "one", "a")
	if _, err := again.Search(ctx, again.Output, contextmode.Query{Handle: output}); err == nil {
		t.Fatal("a finished session's output is still readable")
	}
	if _, err := other.Search(ctx, other.Notes, contextmode.Query{Handle: task}); err == nil {
		t.Fatal("another project read a note")
	}
	if _, err := other.Note(ctx, "done", task); err == nil {
		t.Fatal("another project closed a task")
	}

	note(t, restarted, "done", task)
	if got := summary(t, restarted); strings.Contains(got, "fix the parser") {
		t.Fatalf("closed task = %q", got)
	}
	if err := restarted.PurgeWorkspace(ctx, restarted.Notes); err != nil {
		t.Fatal(err)
	}
	if summary(t, restarted) != "" || summary(t, other) == "" {
		t.Fatal("purge missed this project or reached another")
	}
	for kind, text := range map[string]string{"task": " ", "decision": strings.Repeat("x", maxNoteBytes+1), "order": "x", "done": "ctx_unknown"} {
		if _, err := restarted.Note(ctx, kind, text); err == nil {
			t.Errorf("%s note was accepted", kind)
		}
	}

	for _, suffix := range []string{"", "-wal"} {
		path := filepath.Join(home, ".mindctl", "context.db"+suffix)
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if info, _ := os.Stat(path); info.Mode().Perm() != 0600 || bytes.Contains(body, []byte("unrelated-project")) {
			t.Errorf("%s has mode %v or holds plaintext", path, info.Mode())
		}
	}
}

func TestSummaryIsBounded(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".mindctl"), 0700); err != nil {
		t.Fatal(err)
	}
	local := openLocal(t, home, "one", "a")
	for i := range 40 {
		for _, kind := range []string{"task", "decision", "path"} {
			note(t, local, kind, strings.Repeat("é", 150)+strings.Repeat("x", i))
		}
	}
	got := summary(t, local)
	if len(got) > SummaryBytes || strings.ToValidUTF8(got, "") != got {
		t.Fatalf("summary is %d bytes", len(got))
	}
	for _, want := range []string{"Open tasks:", "Decisions:", "Files changed:", "older; find them"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q", want)
		}
	}
}

func TestApprovalsCoverExactlyOneProject(t *testing.T) {
	home := t.TempDir()
	child := filepath.Join(home, "project", "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(child)
	if err := SetApproval(home, parent, &Approval{Run: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := ApprovalFor(home, parent); err != nil || !got.Run {
		t.Fatalf("approval = %+v, %v", got, err)
	}
	if got, err := ApprovalFor(home, child); err != nil || got.Run {
		t.Fatalf("child approval = %+v, %v", got, err)
	}
	if err := SetApproval(home, parent, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := ApprovalFor(home, parent); got.Run {
		t.Fatal("approval was not withdrawn")
	}
	if err := os.WriteFile(approvalsPath(home), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ApprovalFor(home, parent); err == nil {
		t.Fatal("damaged approvals were accepted")
	}
}
