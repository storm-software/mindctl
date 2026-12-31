// Package contextmode keeps large tool results searchable outside the model
// prompt.
package contextmode

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

var (
	ErrDisabled      = errors.New("contextmode: disabled for this client")
	ErrInvalid       = errors.New("contextmode: invalid request")
	ErrTooLarge      = errors.New("contextmode: source is too large")
	ErrTooManyLeases = errors.New("contextmode: too many live bridges")
	// ErrCursor reports a malformed cursor, or one from another query or from
	// before the searched sources changed. Search again without it.
	ErrCursor = errors.New("contextmode: cursor is no longer valid")
)

// Scope is the authenticated client and its bound workspace and session.
type Scope = storage.ContextScope

// Source is the text returned by one tool call.
type Source struct{ CallID, Text string }

// Query searches every source in the scope, or only Handle when it is set.
// Without Queries it reads Handle exactly, limited to the 1-based inclusive
// lines StartLine through EndLine when they are set.
type Query struct {
	Handle             string
	Queries            []string
	StartLine, EndLine int
	Cursor             string
}

// Snippet is source text with its citation.
type Snippet struct {
	Handle             string
	StartLine, EndLine int
	Text               string
}

// Page is one bounded response. Next is empty on the last page.
type Page struct {
	Snippets []Snippet
	Next     string
}

// Store applies the context manager policy and limits to encrypted storage.
type Store struct {
	db     *sqlite.DB
	policy atomic.Pointer[policy]
	now    func() time.Time
}

type policy struct {
	config.ContextManagerConfig
	limits config.ContextManagerLimits
}

func New(db *sqlite.DB, cfg config.ContextManagerConfig) *Store {
	s := &Store{db: db, now: time.Now}
	s.Configure(cfg)
	return s
}

// Configure replaces the policy and limits. Sources that are already stored
// keep their expiry.
func (s *Store) Configure(cfg config.ContextManagerConfig) {
	s.policy.Store(&policy{ContextManagerConfig: cfg, limits: cfg.Limits()})
}

func validScope(scope Scope) error {
	if scope.ClientID == "" || scope.Workspace == "" || scope.Session == "" {
		return ErrInvalid
	}
	return nil
}

// Put stores source and returns its handle once the write is durable. Storing
// the same call and text again renews the same handle. Every write goes through
// here, so this is where opt-outs are enforced.
func (s *Store) Put(ctx context.Context, scope Scope, source Source) (string, error) {
	if err := validScope(scope); err != nil {
		return "", err
	}
	policy := s.policy.Load()
	if !policy.EnabledFor(scope.ClientID) {
		return "", ErrDisabled
	}
	if int64(len(source.Text)) > policy.limits.MaxSourceBytes {
		return "", ErrTooLarge
	}
	if source.Text == "" || !utf8.ValidString(source.Text) {
		return "", ErrInvalid
	}
	now := s.now()
	return s.db.PutContextSource(ctx, scope, storage.ContextSource{
		CallID: source.CallID, Text: source.Text, Chunks: split(source.Text),
	}, policy.limits.MaxSessionBytes, now, now.Add(policy.limits.Retention))
}

// Enabled reports whether the client's tool results may be stored.
func (s *Store) Enabled(clientID string) bool { return s.policy.Load().EnabledFor(clientID) }

// All returns the scope's live sources in full, oldest first.
func (s *Store) All(ctx context.Context, scope Scope) ([]storage.StoredContextSource, error) {
	if err := validScope(scope); err != nil {
		return nil, err
	}
	return s.db.ReadContextSources(ctx, scope, "", s.now())
}

// Purge deletes handle, or the whole session when handle is empty. Opted-out
// clients can still purge.
func (s *Store) Purge(ctx context.Context, scope Scope, handle string) error {
	if err := validScope(scope); err != nil {
		return err
	}
	return s.db.DeleteContextSources(ctx, scope, handle)
}

// PurgeWorkspace deletes the client's sources from every session in the
// scope's workspace.
func (s *Store) PurgeWorkspace(ctx context.Context, scope Scope) error {
	if err := validScope(scope); err != nil {
		return err
	}
	return s.db.DeleteContextWorkspace(ctx, scope)
}

// Stats counts the session's live sources and their text bytes.
func (s *Store) Stats(ctx context.Context, scope Scope) (sources, bytes int64, err error) {
	if err := validScope(scope); err != nil {
		return 0, 0, err
	}
	return s.db.ContextSourceStats(ctx, scope, s.now())
}
