// Package control runs coding harnesses such as Claude Code and Codex on this
// machine and exposes them as threads that a remote client can drive: it sends
// messages, streams what the agent does, and answers its approval requests.
package control

import "time"

// Permission is how much a thread's agent may do before it asks.
type Permission string

const (
	// Supervised asks before commands and file changes.
	Supervised Permission = "supervised"
	// AutoEdit applies file edits and asks before other actions.
	AutoEdit Permission = "auto-edit"
	// Auto lets the harness's own reviewer approve routine actions.
	Auto Permission = "auto"
	// FullAccess runs commands and edits without asking.
	FullAccess Permission = "full"
)

func (p Permission) valid() bool {
	return p == Supervised || p == AutoEdit || p == Auto || p == FullAccess
}

// Thread and item states.
const (
	StatusIdle    = "idle"
	StatusRunning = "running"
	StatusWaiting = "waiting" // an approval, question or plan needs the user

	itemRunning = "running"
	itemDone    = "done"
	itemFailed  = "failed"
)

// Project is a folder on this machine that threads work in.
type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	Git  bool   `json:"git"`
	// Repos names the repositories directly inside a folder that is not one
	// itself. A thread in such a project works across them.
	Repos     []string  `json:"repos,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Repo is one of the repositories that a thread works across.
type Repo struct {
	Name string `json:"name"`
	// Dir is its checkout: a worktree in the thread's folder, or the
	// repository itself.
	Dir    string `json:"dir"`
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
	// PullRequest and Pull are as on a thread with one repository.
	PullRequest string       `json:"pullRequest,omitempty"`
	Pull        *PullRequest `json:"pull,omitempty"`
}

// File is an attachment. URL is a data URL and is never sent back to clients.
type File struct {
	Name string `json:"name"`
	Type string `json:"type"`
	URL  string `json:"url,omitempty"`
}

// Message is what the user sends an agent.
type Message struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Files []File `json:"files,omitempty"`
}

// Settings choose the harness and how it runs. An empty Model or Effort leaves
// the choice to the harness's own configuration, including a mindctl setup.
type Settings struct {
	Harness    string     `json:"harness"`
	Model      string     `json:"model"`
	Effort     string     `json:"effort"`
	Permission Permission `json:"permission"`
	Plan       bool       `json:"plan"`
}

// Thread is one durable conversation with an agent.
type Thread struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Settings

	// Source is SourceRouter for a conversation that another program has
	// through this router, and Session what identifies it there.
	Source  string `json:"source,omitempty"`
	Session string `json:"session,omitempty"`
	// Parent is the thread whose agent started this one as a worker.
	Parent string `json:"parent,omitempty"`
	// Account is the only one that the thread's agent may use, if it has one.
	Account *AccountRef `json:"account,omitempty"`

	Cwd      string `json:"cwd"`
	Branch   string `json:"branch,omitempty"`
	Base     string `json:"base,omitempty"`
	Worktree bool   `json:"worktree"`
	// PullRequest is the URL of the pull request opened from this thread.
	PullRequest string `json:"pullRequest,omitempty"`
	// Pull is what was last learned about that pull request.
	Pull *PullRequest `json:"pull,omitempty"`
	// Repos are the repositories of a thread that works across several.
	Repos []Repo `json:"repos,omitempty"`
	// Issues are the issues the thread works on: those linked in its messages
	// and those the user added.
	Issues []Issue `json:"issues"`

	Status string    `json:"status"`
	Error  string    `json:"error,omitempty"`
	Turn   int       `json:"turn"`
	Queue  []Message `json:"queue"`
	Paused bool      `json:"paused"`
	// TTY is set while the harness's own interface has the session.
	TTY      bool      `json:"tty,omitempty"`
	Requests []Request `json:"requests"`
	Todos    []Todo    `json:"todos"`
	Commands []Command `json:"commands"`
	Usage    Usage     `json:"usage"`

	Pinned       bool       `json:"pinned"`
	Settled      bool       `json:"settled"`
	Archived     bool       `json:"archived"`
	SnoozedUntil *time.Time `json:"snoozedUntil,omitempty"`

	// Native is the harness's own session ID. Fork opens a copy of it, and
	// ResumeAt cuts it after that native message.
	Native   string `json:"native,omitempty"`
	Fork     bool   `json:"fork,omitempty"`
	ResumeAt string `json:"resumeAt,omitempty"`
	// Head is the latest native message, which a rewind can return to.
	Head string `json:"head,omitempty"`
	// Handoff gives the next session the transcript, because the harness has
	// no session of its own that holds it.
	Handoff bool `json:"handoff,omitempty"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Item is one entry of a thread's transcript.
type Item struct {
	ID   string `json:"id"`
	Seq  int64  `json:"seq"`
	Turn int    `json:"turn"`
	// Kind is user, assistant, reasoning, tool, plan, changes, notice or error.
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`

	Tool     string `json:"tool,omitempty"`
	Title    string `json:"title,omitempty"`
	Input    string `json:"input,omitempty"`
	Output   string `json:"output,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	// Parent is the tool item of the subagent this item belongs to.
	Parent string `json:"parent,omitempty"`

	Files []File `json:"files,omitempty"`
	// Changed lists the files a turn changed, on a changes item.
	Changed []ChangedFile `json:"changed,omitempty"`
	// Steered marks a message sent into a turn already under way. It has no
	// native turn or checkpoint of its own to rewind to.
	Steered bool `json:"steered,omitempty"`
	// Head and NativeTurn locate a user message in the harness's own history.
	Head       string `json:"head,omitempty"`
	NativeTurn string `json:"nativeTurn,omitempty"`
	// Harness and Model answer a user message that started a turn. The
	// thread's own may have changed since.
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Request is something the agent cannot continue without.
type Request struct {
	ID string `json:"id"`
	// Kind is approval, question or plan.
	Kind   string `json:"kind"`
	Tool   string `json:"tool,omitempty"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Session reports whether the harness can remember an approval for the
	// rest of the session.
	Session   bool       `json:"session"`
	Questions []Question `json:"questions,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
}

// Question is one question of a question request.
type Question struct {
	ID      string   `json:"id"`
	Header  string   `json:"header,omitempty"`
	Text    string   `json:"text"`
	Options []Option `json:"options"`
	Multi   bool     `json:"multi"`
	Secret  bool     `json:"secret"`
}

// Option is a suggested answer.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Decisions on a request.
const (
	Accept        = "accept"
	AcceptSession = "session"
	Decline       = "decline"
)

// Answer resolves a request.
type Answer struct {
	RequestID string `json:"requestId"`
	Decision  string `json:"decision"`
	// Message tells the agent why it was declined.
	Message string              `json:"message"`
	Answers map[string][]string `json:"answers"`
}

// Todo is an entry of the agent's own task list.
type Todo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // pending, in_progress or completed
}

// Command is a command or skill of the harness. Name includes its sigil, such
// as "/compact" or "$review", and is what a message starts with.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Usage is the context a thread's session has used.
type Usage struct {
	ContextTokens int64   `json:"contextTokens"`
	ContextWindow int64   `json:"contextWindow"`
	InputTokens   int64   `json:"inputTokens"`
	CachedTokens  int64   `json:"cachedTokens"`
	OutputTokens  int64   `json:"outputTokens"`
	CostUSD       float64 `json:"costUsd"`
	// CacheExpiresAt is when the provider's prompt cache goes cold, if the
	// harness tells, and RewarmUSD what it costs to fill it again, if known.
	CacheExpiresAt *time.Time `json:"cacheExpiresAt,omitempty"`
	RewarmUSD      float64    `json:"rewarmUsd,omitempty"`
}

// ChangedFile is one file of a diff.
type ChangedFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// Harness describes an agent that can be started on this machine.
type Harness struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Installed   bool         `json:"installed"`
	Error       string       `json:"error,omitempty"`
	Models      []Model      `json:"models"`
	Permissions []Permission `json:"permissions"`
	Plan        bool         `json:"plan"`
	Steer       bool         `json:"steer"`
	// Interactive reports whether a thread can open in the harness's own
	// interface.
	Interactive bool `json:"interactive"`
	// Accounts reports that a thread can be bound to an account.
	Accounts bool `json:"accounts"`
}

// Model is one model a harness offers.
type Model struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Efforts     []string `json:"efforts"`
}

// Error is a failure whose message is safe and useful to show the user.
type Error struct {
	NotFound bool
	Message  string
}

func (e *Error) Error() string { return e.Message }

func fail(message string) error { return &Error{Message: message} }

var (
	errNoThread     = &Error{NotFound: true, Message: "thread not found"}
	errNoCheckpoint = &Error{NotFound: true, Message: "this turn has no checkpoint"}
)
