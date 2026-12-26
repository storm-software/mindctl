package control

import (
	"slices"
	"testing"
)

func TestIssueLinks(t *testing.T) {
	text := `Fix https://github.com/storm-software/mindctl/issues/12#issuecomment-3, see
(https://gitlab.example.com/group/sub/repo/-/issues/7) and <https://linear.app/storm/issue/ENG-42/slow-start>.
Also https://storm.atlassian.net/browse/OPS-9?focused=1. Not https://github.com/a/b/pull/3 or http://github.com/a/b/issues/4.`
	labels := []string{}
	for _, issue := range issuesIn(text) {
		labels = append(labels, issue.Label+" "+issue.URL)
	}
	want := []string{
		"storm-software/mindctl#12 https://github.com/storm-software/mindctl/issues/12",
		"group/sub/repo#7 https://gitlab.example.com/group/sub/repo/-/issues/7",
		"ENG-42 https://linear.app/storm/issue/ENG-42/slow-start",
		"OPS-9 https://storm.atlassian.net/browse/OPS-9",
	}
	if !slices.Equal(labels, want) {
		t.Fatalf("found %q", labels)
	}
	if body := withIssues("Done.\nRefs https://linear.app/storm/issue/ENG-42/slow-start", issuesIn(text)[2:]); body !=
		"Done.\nRefs https://linear.app/storm/issue/ENG-42/slow-start\n\nRefs https://storm.atlassian.net/browse/OPS-9" {
		t.Fatalf("body = %q", body)
	}
	for _, bad := range []string{"javascript:alert(1)", "http://example.com/1", "https://user:pass@example.com/1", "ENG-42", ""} {
		if _, err := parseIssues([]string{bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestThreadsLinkIssues(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "hello https://github.com/a/b/issues/1 https://github.com/a/b/issues/1")
	view, _ := eventually(t, m, thread.ID, "the turn", turns(1))
	if len(view.Issues) != 1 || view.Issues[0].Label != "a/b#1" {
		t.Fatalf("issues = %+v", view.Issues)
	}
	if err := m.UpdateThread(thread.ID, Changes{Issues: &[]string{"https://tracker.example.com/t/5"}}); err != nil {
		t.Fatal(err)
	}
	if view, _ = eventually(t, m, thread.ID, "the change", turns(1)); len(view.Issues) != 1 || view.Issues[0].Label != "tracker.example.com/t/5" {
		t.Fatalf("issues = %+v", view.Issues)
	}
}
