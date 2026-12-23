package contextbridge

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/contextmode"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

const (
	// SummaryBytes bounds what a resumed session is told.
	SummaryBytes = 2048
	maxNoteBytes = 4096
	localClient  = "local"
)

// Local stores command output and notes on this machine, encrypted. Nothing in
// it reaches the gateway except through an agent's own request.
type Local struct {
	*contextmode.Store
	// Output belongs to this bridge process. Notes belong to the project, so
	// they outlive a restart.
	Output, Notes contextmode.Scope
	db            *sqlite.DB
}

// OpenLocal opens the store. Key is the user's private context key, workspace
// identifies the project, and session the bridge process.
func OpenLocal(ctx context.Context, home string, key []byte, workspace, session string, cfg config.ContextManagerConfig) (*Local, error) {
	path := filepath.Join(home, ".mindctl", "context.db")
	// SQLite gives its other files the database's permissions.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open the local context store: %w", err)
	}
	_ = file.Close()
	sum := sha256.Sum256(append([]byte("mindctl-context-local\x00"), key...))
	keyring, err := contentcrypto.New(localClient, map[string][]byte{localClient: sum[:]})
	if err != nil {
		return nil, err
	}
	db, err := sqlite.Open(ctx, sqlite.Options{Path: path, Keyring: keyring})
	if err != nil {
		return nil, fmt.Errorf("open the local context store: %w", err)
	}
	return &Local{
		Store: contextmode.New(db, cfg), db: db,
		Output: contextmode.Scope{ClientID: localClient, Workspace: workspace, Session: "output:" + session},
		Notes:  contextmode.Scope{ClientID: localClient, Workspace: workspace, Session: "notes"},
	}, nil
}

// Close deletes this process's command output, which nothing can read any
// more, and closes the store.
func (l *Local) Close(ctx context.Context) error {
	return errors.Join(l.Purge(ctx, l.Output, ""), l.db.Close())
}

// CloseNotes closes a store that holds no command output.
func (l *Local) CloseNotes() error { return l.db.Close() }

// noteKinds are in the order a summary lists them, with each one's share of it.
var noteKinds = []struct {
	kind, heading string
	share         int
}{
	{"task", "Open tasks", 800},
	{"decision", "Decisions", 700},
	{"path", "Files changed", 350},
}

// Note records a decision, task or changed path and returns its ID. Kind "done"
// instead closes the task whose ID is text.
func (l *Local) Note(ctx context.Context, kind, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > maxNoteBytes {
		return "", fmt.Errorf("a note needs 1 to %d bytes of text", maxNoteBytes)
	}
	if kind == "done" {
		sources, err := l.All(ctx, l.Notes)
		if err != nil {
			return "", err
		}
		for _, source := range sources {
			if noteKind, _ := splitNote(source); source.Handle == text && noteKind == "task" {
				return text, l.Purge(ctx, l.Notes, text)
			}
		}
		return "", errors.New("no open task has that ID; ctx_resume lists them")
	}
	if kind != "decision" && kind != "task" && kind != "path" {
		return "", errors.New("kind must be decision, task, path or done")
	}
	return l.Put(ctx, l.Notes, contextmode.Source{CallID: kind, Text: kind + ": " + text})
}

func splitNote(source storage.StoredContextSource) (kind, text string) {
	var whole strings.Builder
	for _, chunk := range source.Chunks {
		whole.WriteString(chunk.Text)
	}
	kind, text, _ = strings.Cut(whole.String(), ": ")
	return kind, text
}

// Summary lists the project's notes, newest first, in at most SummaryBytes. It
// is empty when there are none.
func (l *Local) Summary(ctx context.Context) (string, error) {
	sources, err := l.All(ctx, l.Notes)
	if err != nil || len(sources) == 0 {
		return "", err
	}
	slices.Reverse(sources)
	var summary strings.Builder
	for _, section := range noteKinds {
		var lines strings.Builder
		hidden := 0
		for _, source := range sources {
			kind, text := splitNote(source)
			if kind != section.kind {
				continue
			}
			line := "- " + shorten(text, 200)
			if kind != "path" {
				line += " [" + source.Handle + "]"
			}
			if hidden > 0 || lines.Len()+len(line)+1 > section.share {
				hidden++
				continue
			}
			lines.WriteString(line + "\n")
		}
		if lines.Len() == 0 {
			continue
		}
		fmt.Fprintf(&summary, "%s:\n%s", section.heading, lines.String())
		if hidden > 0 {
			fmt.Fprintf(&summary, "- %d older; find them with ctx_resume queries\n", hidden)
		}
	}
	return summary.String(), nil
}
