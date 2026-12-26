package control

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const maxIssues = 20

// Issue is a link to the issue a thread works on, in any tracker.
type Issue struct {
	URL string `json:"url"`
	// Label is the short name, such as "storm-software/mindctl#12" or "ENG-7".
	Label string `json:"label"`
}

var (
	links = regexp.MustCompile(`https://[^\s<>"'` + "`" + `)\]]+`)
	// GitHub and Gitea have /owner/repo/issues/1, GitLab /group/repo/-/issues/1.
	numbered = regexp.MustCompile(`^/(.+?)(?:/-)?/issues/(\d+)$`)
	// Linear has /team/issue/ENG-7/title, and Jira /browse/ENG-7.
	keyed = regexp.MustCompile(`(?:^/[^/]+/issue|/browse)/([A-Za-z][A-Za-z0-9_]*-\d+)(?:/|$)`)
)

// issueLink returns the issue at a URL, and whether it is one that a known
// kind of tracker would have.
func issueLink(raw string) (issue Issue, known bool, err error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return Issue{}, false, fail("an issue link must be an https:// URL")
	}
	parsed.Fragment, parsed.RawQuery = "", ""
	path := strings.TrimSuffix(parsed.Path, "/")
	parsed.Path, parsed.RawPath = path, ""
	issue.URL = parsed.String()
	if match := numbered.FindStringSubmatch(path); match != nil {
		issue.Label = match[1] + "#" + match[2]
		return issue, true, nil
	}
	if match := keyed.FindStringSubmatch(path); match != nil {
		issue.Label = strings.ToUpper(match[1])
		return issue, true, nil
	}
	issue.Label = parsed.Hostname() + path
	return issue, false, nil
}

// issuesIn finds the links to issues in a message.
func issuesIn(text string) []Issue {
	found := []Issue{}
	for _, link := range links.FindAllString(text, -1) {
		if issue, known, err := issueLink(strings.TrimRight(link, ".,;:!?*_")); err == nil && known {
			found = append(found, issue)
		}
	}
	return found
}

// linkIssues adds issues that are not linked yet. The caller holds mu.
func (t *thread) linkIssues(issues []Issue) {
	for _, issue := range issues {
		if len(t.Issues) < maxIssues && !slices.Contains(t.Issues, issue) {
			t.Issues = append(slices.Clone(t.Issues), issue)
		}
	}
}

// parseIssues checks links that the user set.
func parseIssues(raw []string) ([]Issue, error) {
	if len(raw) > maxIssues {
		return nil, fail("a thread can link at most 20 issues")
	}
	issues := []Issue{}
	for _, link := range raw {
		issue, _, err := issueLink(link)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(issues, issue) {
			issues = append(issues, issue)
		}
	}
	return issues, nil
}

// withIssues adds the linked issues to a pull request's description, unless
// it already names them. "Refs" links without closing them on merge.
func withIssues(body string, issues []Issue) string {
	missing := []string{}
	for _, issue := range issues {
		if !strings.Contains(body, issue.URL) {
			missing = append(missing, "Refs "+issue.URL)
		}
	}
	return strings.TrimSpace(body + "\n\n" + strings.Join(missing, "\n"))
}
