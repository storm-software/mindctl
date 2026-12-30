package control

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	maxFailingLogs = 5
	maxLogLines    = 150
	maxLogBytes    = 16 << 10
	// pullInterval is how often open pull requests are asked about again.
	pullInterval = 2 * time.Minute
)

// PullRequest is how a thread's pull request stands.
type PullRequest struct {
	URL string `json:"url"`
	// State is OPEN, MERGED or CLOSED, and empty without a pull request.
	State string `json:"state"`
	Draft bool   `json:"draft"`
	// Review is APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED or empty.
	Review  string `json:"review"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Pending int    `json:"pending"`
}

type check struct{ Name, Bucket, Link string }

var (
	pullLink = regexp.MustCompile(`^https://([^/\s]+)/([^/\s]+)/([^/\s]+)/pull/(\d+)`)
	runLink  = regexp.MustCompile(`/actions/runs/(\d+)/job/(\d+)`)
)

// gh runs the GitHub CLI in a thread's folder and decodes what it prints,
// also when it reports a failure, as it does for failing checks.
func (m *Manager) gh(dir string, result any, arguments ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	output, err := run(ctx, dir, m.env, "gh", arguments...)
	if json.Unmarshal([]byte(output), result) == nil {
		return nil
	}
	if err == nil {
		err = fail("gh " + arguments[0] + " printed something unexpected")
	}
	return err
}

func (m *Manager) checks(dir, url string) ([]check, error) {
	checks := []check{}
	err := m.gh(dir, &checks, "pr", "checks", url, "--json", "name,bucket,link")
	if err != nil && strings.Contains(err.Error(), "no checks reported") {
		return checks, nil
	}
	return checks, err
}

// watchPulls asks again about the pull requests that are open, so that a
// failed check or a review reaches the dashboard without anyone asking.
func (m *Manager) watchPulls() {
	ticker := time.NewTicker(pullInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
		}
		m.mu.Lock()
		open := []string{}
		for _, t := range m.threads {
			watched := t.PullRequest != "" && (t.Pull == nil || t.Pull.State == "OPEN")
			for _, member := range t.Repos {
				watched = watched || member.PullRequest != "" && (member.Pull == nil || member.Pull.State == "OPEN")
			}
			if watched {
				open = append(open, t.ID)
			}
		}
		m.mu.Unlock()
		for _, id := range open {
			_, _ = m.PullRequest(id) // Asked again at the next tick.
		}
	}
}

// PullRequest reports the thread's pull request and its checks. It also
// finds a pull request that the agent opened for the thread's branch itself.
// A thread that works across repositories has one for each, kept in Repos.
func (m *Manager) PullRequest(id string) (PullRequest, error) {
	t, tree, err := m.tree(id)
	if err != nil {
		return PullRequest{}, err
	}
	if len(t.Repos) == 0 {
		pull, err := m.pullIn(tree.dir, t.PullRequest)
		m.mu.Lock()
		defer m.mu.Unlock()
		// Kept on the thread, so that every client hears of a change.
		if t := m.threads[id]; t != nil && err == nil && pull.URL != "" && (t.Pull == nil || *t.Pull != pull) {
			t.PullRequest, t.Pull = pull.URL, &pull
			m.touch(t)
		}
		return pull, err
	}
	var failed error
	for _, member := range t.Repos {
		pull, err := m.pullIn(member.Dir, member.PullRequest)
		if err != nil {
			failed = fail(member.Name + ": " + err.Error())
			continue
		}
		m.mu.Lock()
		if t := m.threads[id]; t != nil && pull.URL != "" {
			index := slices.IndexFunc(t.Repos, func(other Repo) bool { return other.Name == member.Name })
			if index >= 0 && (t.Repos[index].Pull == nil || *t.Repos[index].Pull != pull) {
				t.Repos[index].PullRequest, t.Repos[index].Pull = pull.URL, &pull
				m.touch(t)
			}
		}
		m.mu.Unlock()
	}
	return PullRequest{}, failed
}

// pullIn asks gh about the pull request with that URL or, without one, the
// pull request of the branch that is checked out in dir.
func (m *Manager) pullIn(dir, known string) (PullRequest, error) {
	arguments := []string{"pr", "view", "--json", "url,state,isDraft,reviewDecision"}
	if known != "" {
		arguments = append(arguments[:2], append([]string{known}, arguments[2:]...)...)
	}
	var view struct {
		URL, State, ReviewDecision string
		IsDraft                    bool
	}
	if err := m.gh(dir, &view, arguments...); err != nil {
		if known == "" {
			return PullRequest{}, nil // The branch has none, or gh cannot say.
		}
		return PullRequest{}, err
	}
	pull := PullRequest{URL: view.URL, State: view.State, Draft: view.IsDraft, Review: view.ReviewDecision}
	if pull.State != "OPEN" {
		return pull, nil
	}
	checks, err := m.checks(dir, pull.URL)
	// GitHub lets no fine-grained token read checks. The rest still holds.
	if err != nil && strings.Contains(err.Error(), "not accessible by personal access token") {
		err = nil
	}
	for _, check := range checks {
		switch check.Bucket {
		case "pass":
			pull.Passed++
		case "fail", "cancel":
			pull.Failed++
		case "pending":
			pull.Pending++
		}
	}
	return pull, err
}

// logEnd keeps the end of a log, where the failure is.
func logEnd(log string) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	log = strings.Join(lines[max(0, len(lines)-maxLogLines):], "\n")
	if len(log) > maxLogBytes {
		log = log[len(log)-maxLogBytes:]
	}
	return strings.ToValidUTF8(log, "")
}

// Feedback sends the agent what the pull request's failing checks or its
// reviewers say, as a message from the user.
func (m *Manager) Feedback(id, kind string) error {
	if err := m.owned(id); err != nil {
		return err
	}
	t, tree, err := m.tree(id)
	if err != nil {
		return err
	}
	message := ""
	if len(t.Repos) == 0 {
		if message, err = m.feedbackIn(tree.dir, t.PullRequest, kind); err != nil {
			return err
		}
	}
	// Of several pull requests, those that have something to say.
	for _, member := range t.Repos {
		if member.PullRequest == "" {
			continue
		}
		text, failed := m.feedbackIn(member.Dir, member.PullRequest, kind)
		if failed != nil {
			err = failed
			continue
		}
		message += "In " + member.Name + ":\n\n" + text + "\n"
	}
	if message == "" {
		return cmp.Or(err, error(fail("this thread has no pull request on GitHub")))
	}
	if len(message) > maxText {
		message = strings.ToValidUTF8(message[:maxText], "")
	}
	_, err = m.Send(id, Message{Text: message}, false)
	return err
}

// feedbackIn writes that message for one pull request.
func (m *Manager) feedbackIn(dir, pullRequest, kind string) (string, error) {
	tree, t := repo{dir, m.env}, Thread{PullRequest: pullRequest}
	link := pullLink.FindStringSubmatch(t.PullRequest)
	if link == nil {
		return "", fail("this thread has no pull request on GitHub")
	}
	host, repository, number := link[1], link[2]+"/"+link[3], link[4]
	var text strings.Builder
	switch kind {
	case "checks":
		checks, err := m.checks(tree.dir, t.PullRequest)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&text, "These checks fail on the pull request %s. Find the cause and fix it.\n", t.PullRequest)
		logs := 0
		for _, check := range checks {
			if check.Bucket != "fail" && check.Bucket != "cancel" {
				continue
			}
			fmt.Fprintf(&text, "\n## %s\n\n%s\n", check.Name, check.Link)
			job := runLink.FindStringSubmatch(check.Link)
			if job == nil || logs == maxFailingLogs {
				continue
			}
			logs++
			ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
			log, err := run(ctx, tree.dir, m.env, "gh", "run", "view", job[1], "--repo", host+"/"+repository, "--job", job[2], "--log-failed")
			cancel()
			if err == nil && strings.TrimSpace(log) != "" {
				fmt.Fprintf(&text, "\nThe end of its log:\n\n```\n%s\n```\n", logEnd(log))
			}
		}
		if logs == 0 && !strings.Contains(text.String(), "\n## ") {
			return "", fail("no check fails on the pull request")
		}
	case "reviews":
		var view struct {
			Reviews, Comments []struct {
				Author      struct{ Login string }
				Body, State string
			}
		}
		if err := m.gh(tree.dir, &view, "pr", "view", t.PullRequest, "--json", "reviews,comments"); err != nil {
			return "", err
		}
		// ponytail: the REST list has no "resolved"; resolved threads are sent
		// too. Use GraphQL reviewThreads if that gets noisy.
		var inline []struct {
			User       struct{ Login string }
			Path, Body string
			Line       int
		}
		if err := m.gh(tree.dir, &inline, "api", "--hostname", host, "repos/"+repository+"/pulls/"+number+"/comments?per_page=100"); err != nil {
			return "", err
		}
		fmt.Fprintf(&text, "Address this review feedback on the pull request %s. Say so if you disagree with a point instead of changing the code.\n", t.PullRequest)
		count := 0
		for _, comment := range append(view.Reviews, view.Comments...) {
			if strings.TrimSpace(comment.Body) != "" {
				count++
				fmt.Fprintf(&text, "\n## %s %s\n\n%s\n", comment.Author.Login, strings.ToLower(strings.ReplaceAll(comment.State, "_", " ")), strings.TrimSpace(comment.Body))
			}
		}
		for _, comment := range inline {
			count++
			fmt.Fprintf(&text, "\n## %s on %s:%d\n\n%s\n", comment.User.Login, comment.Path, comment.Line, strings.TrimSpace(comment.Body))
		}
		if count == 0 {
			return "", fail("the pull request has no review feedback yet")
		}
	default:
		return "", fail("unknown kind of feedback")
	}
	return text.String(), nil
}
