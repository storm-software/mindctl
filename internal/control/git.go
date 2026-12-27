package control

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	gitTimeout     = time.Minute
	networkTimeout = 3 * time.Minute
	maxDiff        = 1 << 20
	refRoot        = "refs/mindctl/"
)

// run executes a tool in dir and returns its stdout. A failure carries the
// tool's own message, which is what the user needs to fix it, and what the
// tool printed before it failed.
func run(ctx context.Context, dir string, env []string, name string, arguments ...string) (string, error) {
	command := exec.CommandContext(ctx, name, arguments...)
	command.Dir, command.Env = dir, append(append([]string{}, env...), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "LC_ALL=C")
	command.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fail(name + " is not installed")
		}
		if ctx.Err() != nil {
			return "", fail(name + " " + arguments[0] + " took too long")
		}
		// With what it printed: gh reports failing checks as a failure.
		return stdout.String(), fail(name + " " + arguments[0] + ": " + firstNonEmpty(strings.TrimSpace(stderr.String()), strings.TrimSpace(stdout.String()), err.Error()))
	}
	return stdout.String(), nil
}

// repo runs git in one working tree.
type repo struct {
	dir string
	env []string
}

func (g repo) git(arguments ...string) (string, error) {
	return g.with(nil, arguments...)
}

func (g repo) with(env []string, arguments ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	return run(ctx, g.dir, append(append([]string{}, g.env...), env...), "git", arguments...)
}

func (g repo) line(arguments ...string) string {
	output, err := g.git(arguments...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

// top moves to the root of the working tree, or reports false outside one.
func (g repo) top() (repo, bool) {
	root := g.line("rev-parse", "--show-toplevel")
	return repo{dir: filepath.FromSlash(root), env: g.env}, root != ""
}

// withIndex runs action with a temporary index that matches the files on disk,
// so nothing here touches what the user has staged.
func (g repo) withIndex(action func(env []string, tree string) error) error {
	dir, err := os.MkdirTemp("", "mindctl-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	index := filepath.Join(dir, "index")
	// Starting from the real index keeps its file stats, so unchanged files
	// are not read again.
	if current, err := os.ReadFile(g.line("rev-parse", "--path-format=absolute", "--git-path", "index")); err == nil {
		if err := os.WriteFile(index, current, 0o600); err != nil {
			return err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	// ponytail: untracked files of any size are stored too; add a size limit
	// if checkpoints of large generated files become a problem.
	if _, err := g.with(env, "add", "--all", "."); err != nil {
		return err
	}
	tree, err := g.with(env, "write-tree")
	if err != nil {
		return err
	}
	return action(env, strings.TrimSpace(tree))
}

// snapshot stores the files on disk as a commit under a hidden ref.
func (g repo) snapshot(ref string) error {
	return g.withIndex(func(_ []string, tree string) error {
		return g.keep(ref, tree)
	})
}

func (g repo) keep(ref, tree string) error {
	identity := []string{"GIT_AUTHOR_NAME=mindctl", "GIT_AUTHOR_EMAIL=mindctl@localhost", "GIT_COMMITTER_NAME=mindctl", "GIT_COMMITTER_EMAIL=mindctl@localhost"}
	commit, err := g.with(identity, "-c", "commit.gpgSign=false", "commit-tree", tree, "-m", "mindctl checkpoint")
	if err != nil {
		return err
	}
	_, err = g.git("update-ref", ref, strings.TrimSpace(commit))
	return err
}

// restore returns the files on disk to a snapshot. It first keeps the present
// state under undo, and leaves ignored files, commits and the index alone.
func (g repo) restore(ref, undo string) error {
	return g.withIndex(func(env []string, tree string) error {
		if err := g.keep(undo, tree); err != nil {
			return err
		}
		_, err := g.with(env, "read-tree", "-m", "-u", tree, ref+"^{tree}")
		return err
	})
}

func (g repo) has(ref string) bool { return g.line("rev-parse", "--verify", "--quiet", ref) != "" }

// Diff is a set of changes, as counts and as a patch.
type Diff struct {
	Files     []ChangedFile `json:"files"`
	Patch     string        `json:"patch"`
	Truncated bool          `json:"truncated"`
}

func (g repo) counts(from, to string) ([]ChangedFile, error) {
	output, err := g.git("diff", "--numstat", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	files := []ChangedFile{}
	for _, line := range strings.Split(output, "\x00") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		added, _ := strconv.Atoi(fields[0]) // "-" for binary files
		removed, _ := strconv.Atoi(fields[1])
		files = append(files, ChangedFile{Path: fields[2], Added: added, Removed: removed})
	}
	return files, nil
}

func (g repo) diff(from, to string) (Diff, error) {
	return g.diffIn("", from, to)
}

// diffIn is diff with every path under folder, for a repository that is
// shown as one of several.
func (g repo) diffIn(folder, from, to string) (Diff, error) {
	files, err := g.counts(from, to)
	if err != nil {
		return Diff{}, err
	}
	arguments := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames"}
	if folder != "" {
		for index := range files {
			files[index].Path = folder + "/" + files[index].Path
		}
		arguments = append(arguments, "--src-prefix=a/"+folder+"/", "--dst-prefix=b/"+folder+"/")
	}
	patch, err := g.git(append(arguments, from, to)...)
	if err != nil {
		return Diff{}, err
	}
	diff := Diff{Files: files, Patch: patch}
	if len(patch) > maxDiff {
		diff.Patch, diff.Truncated = strings.ToValidUTF8(patch[:maxDiff], ""), true
	}
	return diff, nil
}

// emptyTree is what a repository without commits is compared to.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// uncommitted compares the files on disk with a commit.
func (g repo) uncommitted(base string) (diff Diff, err error) {
	return g.uncommittedIn("", base)
}

func (g repo) uncommittedIn(folder, base string) (diff Diff, err error) {
	if base == "" || !g.has(base) {
		base = emptyTree
	}
	err = g.withIndex(func(_ []string, tree string) error {
		diff, err = g.diffIn(folder, base, tree)
		return err
	})
	return diff, err
}

// GitStatus describes a thread's working tree.
type GitStatus struct {
	Repository  bool     `json:"repository"`
	Branch      string   `json:"branch"`
	Changed     int      `json:"changed"`
	Upstream    string   `json:"upstream"`
	Ahead       int      `json:"ahead"`
	Behind      int      `json:"behind"`
	Remote      bool     `json:"remote"`
	PullRequest bool     `json:"canOpenPullRequest"`
	Branches    []string `json:"branches"`
}

func (g repo) status() (GitStatus, error) {
	status := GitStatus{Branches: []string{}}
	top, ok := g.top()
	if !ok {
		return status, nil
	}
	output, err := top.git("status", "--porcelain=v2", "--branch", "-z")
	if err != nil {
		return status, err
	}
	status.Repository = true
	for _, line := range strings.Split(output, "\x00") {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			status.Branch = strings.TrimPrefix(line, "# branch.head ")
		case strings.HasPrefix(line, "# branch.upstream "):
			status.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			for _, field := range strings.Fields(line)[2:] {
				count, _ := strconv.Atoi(field[1:])
				if field[0] == '+' {
					status.Ahead = count
				} else {
					status.Behind = count
				}
			}
		case len(line) > 2 && strings.ContainsRune("12u?", rune(line[0])) && line[1] == ' ':
			status.Changed++
		}
	}
	status.Remote = top.line("remote") != ""
	if status.Upstream == "" && status.Remote {
		// A branch that was never pushed: what no remote has.
		status.Ahead, _ = strconv.Atoi(top.line("rev-list", "--count", "HEAD", "--not", "--remotes"))
	}
	_, err = exec.LookPath("gh")
	status.PullRequest = err == nil && status.Remote
	status.Branches = top.branches()
	return status, nil
}

func (g repo) branches() []string {
	branches := []string{}
	for _, name := range strings.Split(g.line("for-each-ref", "--sort=-committerdate", "--count=200", "--format=%(refname:short)", "refs/heads"), "\n") {
		if name != "" {
			branches = append(branches, name)
		}
	}
	return branches
}

func (g repo) checkBranch(name string) error {
	if _, err := g.git("check-ref-format", "--branch", name); err != nil || strings.HasPrefix(name, "-") {
		return fail("that is not a valid branch name")
	}
	return nil
}

// files lists tracked and untracked paths that contain query, for mentions.
func (g repo) files(query string, limit int) ([]string, error) {
	output, err := g.git("ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate")
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	found := []string{}
	for _, path := range strings.Split(output, "\x00") {
		if path != "" && strings.Contains(strings.ToLower(path), query) {
			if found = append(found, path); len(found) == limit {
				break
			}
		}
	}
	return found, nil
}
