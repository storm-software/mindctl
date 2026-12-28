package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeGH = `#!/bin/sh
view='{"url":"https://github.com/o/r/pull/7","state":"OPEN","isDraft":false,"reviewDecision":"CHANGES_REQUESTED"}'
case "$*" in
"pr view --json url"*) [ -f "$GH_NONE" ] && { echo "no pull requests found for branch" >&2; exit 1; }; echo "$view" ;;
"pr view https://github.com/o/r/pull/7 --json url"*) echo "$view" ;;
"pr view https://github.com/o/r/pull/7 --json reviews,comments")
  echo '{"reviews":[{"author":{"login":"ann"},"body":"Rename it","state":"CHANGES_REQUESTED"},{"author":{"login":"bob"},"body":"","state":"APPROVED"}],"comments":[]}' ;;
"pr checks https://github.com/o/r/pull/7 --json name,bucket,link")
  [ -f "$GH_NONE.checks" ] && { echo "GraphQL: Resource not accessible by personal access token (node.statusCheckRollup)" >&2; exit 1; }
  echo '[{"name":"lint","bucket":"fail","link":"https://github.com/o/r/actions/runs/11/job/22"},{"name":"test","bucket":"pass","link":""},{"name":"deploy","bucket":"pending","link":""}]'
  exit 1 ;;
"run view 11 --repo github.com/o/r --job 22 --log-failed") echo "lint	step	unused variable x" ;;
"api --hostname github.com repos/o/r/pulls/7/comments"*) echo '[{"user":{"login":"ann"},"path":"main.go","line":12,"body":"Handle the error"}]' ;;
*) echo "unexpected: $*" >&2; exit 2 ;;
esac
`

func TestPullRequestFeedback(t *testing.T) {
	fakeOnPath(t)
	bin, none := t.TempDir(), filepath.Join(t.TempDir(), "none")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_NONE", none)
	m := testManager(t, testStore(t), t.TempDir())
	thread := newThread(t, m, testRepository(t), Settings{Harness: "claude", Permission: FullAccess})

	// A branch without a pull request has no state, and nothing to send.
	if err := os.WriteFile(none, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if pull, err := m.PullRequest(thread.ID); err != nil || pull.State != "" {
		t.Fatalf("without a pull request: %+v %v", pull, err)
	}
	if err := m.Feedback(thread.ID, "checks"); err == nil {
		t.Fatal("sent the checks of no pull request")
	}

	// A pull request the agent opened itself is found by its branch.
	if err := os.Remove(none); err != nil {
		t.Fatal(err)
	}
	pull, err := m.PullRequest(thread.ID)
	if err != nil || pull != (PullRequest{URL: "https://github.com/o/r/pull/7", State: "OPEN", Review: "CHANGES_REQUESTED", Passed: 1, Failed: 1, Pending: 1}) {
		t.Fatalf("pull request: %+v %v", pull, err)
	}
	if found, _, _ := m.tree(thread.ID); found.PullRequest != pull.URL {
		t.Fatalf("the thread's pull request is %q", found.PullRequest)
	}

	// A token that may not read checks still shows the pull request, but asking
	// for its checks says why there are none.
	if err := os.WriteFile(none+".checks", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pull, err = m.PullRequest(thread.ID)
	if err != nil || pull != (PullRequest{URL: "https://github.com/o/r/pull/7", State: "OPEN", Review: "CHANGES_REQUESTED"}) {
		t.Fatalf("pull request without its checks: %+v %v", pull, err)
	}
	if err := m.Feedback(thread.ID, "checks"); err == nil || !strings.Contains(err.Error(), "not accessible") {
		t.Fatalf("sent checks it can't read: %v", err)
	}
	if err := os.Remove(none + ".checks"); err != nil {
		t.Fatal(err)
	}

	said := func(turn int) string {
		_, items := eventually(t, m, thread.ID, "the turn ends", turns(turn))
		body, _ := json.Marshal(items)
		return string(body)
	}
	if err := m.Feedback(thread.ID, "checks"); err != nil {
		t.Fatal(err)
	}
	if text := said(1); !strings.Contains(text, "## lint") || !strings.Contains(text, "unused variable x") || strings.Contains(text, "## test") {
		t.Fatalf("the checks sent: %s", text)
	}
	if err := m.Feedback(thread.ID, "reviews"); err != nil {
		t.Fatal(err)
	}
	if text := said(2); !strings.Contains(text, "## ann changes requested") || !strings.Contains(text, "Rename it") ||
		!strings.Contains(text, "## ann on main.go:12") || !strings.Contains(text, "Handle the error") || strings.Contains(text, "## bob") {
		t.Fatalf("the reviews sent: %s", text)
	}
	if err := m.Feedback(thread.ID, "other"); err == nil {
		t.Fatal("sent an unknown kind of feedback")
	}
}
