package contextmode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

var owner = Scope{ClientID: "client", Workspace: "/work/private-workspace", Session: "private-session"}

func openStore(t *testing.T, cfg config.ContextManagerConfig) (*Store, *time.Time, string) {
	t.Helper()
	keyring, err := contentcrypto.New("active", map[string][]byte{"active": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "router.db")
	db, err := sqlite.Open(context.Background(), sqlite.Options{Path: path, Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := New(db, cfg)
	store.now = func() time.Time { return now }
	return store, &now, path
}

func put(t *testing.T, store *Store, scope Scope, callID, text string) string {
	t.Helper()
	handle, err := store.Put(context.Background(), scope, Source{CallID: callID, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func TestSourceScopeReplayAndExpiry(t *testing.T) {
	ctx := context.Background()
	store, now, path := openStore(t, config.ContextManagerConfig{DisabledClients: []string{"build-bot"}})
	const text = "first line\nplaintext_sentinel_7731\nlast line\n"

	handle := put(t, store, owner, "call-1", text)
	if again := put(t, store, owner, "call-1", text); again != handle {
		t.Fatalf("replay changed the handle: %s then %s", handle, again)
	}
	changed := put(t, store, owner, "call-1", text+"changed")
	if changed == handle || put(t, store, owner, "call-2", text) == handle {
		t.Fatal("changed output or another call reused a handle")
	}

	for _, other := range []Scope{
		{ClientID: "other", Workspace: owner.Workspace, Session: owner.Session},
		{ClientID: owner.ClientID, Workspace: "/work/other", Session: owner.Session},
		{ClientID: owner.ClientID, Workspace: owner.Workspace, Session: "other"},
	} {
		if put(t, store, other, "call-1", text) == handle {
			t.Fatalf("scope %+v shares a handle", other)
		}
		if _, err := store.Search(ctx, other, Query{Handle: handle}); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("cross-scope read error = %v", err)
		}
		if err := store.Purge(ctx, other, handle); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("cross-scope purge error = %v", err)
		}
	}
	for _, incomplete := range []Scope{{}, {ClientID: "client", Session: "s"}, {ClientID: "client", Workspace: "w"}} {
		if _, err := store.Put(ctx, incomplete, Source{Text: text}); err == nil {
			t.Fatalf("incomplete scope %+v accepted", incomplete)
		}
		if err := store.Purge(ctx, incomplete, ""); err == nil {
			t.Fatalf("incomplete scope %+v purged", incomplete)
		}
	}

	// An opted-out client writes nothing but keeps its scoped reads.
	bot := Scope{ClientID: "build-bot", Workspace: "w", Session: "s"}
	if _, err := store.Put(ctx, bot, Source{Text: text}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled client error = %v", err)
	}
	if _, err := store.Search(ctx, bot, Query{Queries: []string{"line"}}); err != nil {
		t.Fatalf("disabled client read error = %v", err)
	}

	for _, suffix := range []string{"", "-wal"} {
		raw, err := os.ReadFile(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"plaintext_sentinel_7731", "private-workspace", "private-session"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("%q persisted in plaintext in %q", secret, suffix)
			}
		}
	}

	// A replay renews the source; without one it expires.
	*now = now.Add(23 * time.Hour)
	if put(t, store, owner, "call-1", text) != handle {
		t.Fatal("replay before expiry changed the handle")
	}
	*now = now.Add(2 * time.Hour)
	if _, err := store.Search(ctx, owner, Query{Handle: handle}); err != nil {
		t.Fatalf("renewed source error = %v", err)
	}
	if _, err := store.Search(ctx, owner, Query{Handle: changed}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expired read error = %v", err)
	}
	*now = now.Add(24 * time.Hour)
	fresh := put(t, store, owner, "call-1", text)
	if fresh == handle {
		t.Fatal("expired handle was revived")
	}
	if err := store.Purge(ctx, owner, fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Search(ctx, owner, Query{Handle: fresh}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("purged read error = %v", err)
	}
}

func TestSourceLimits(t *testing.T) {
	source, session := int64(100), int64(150)
	store, _, _ := openStore(t, config.ContextManagerConfig{MaxSourceBytes: &source, MaxSessionBytes: &session})
	first := put(t, store, owner, "1", strings.Repeat("a", 100))
	for _, tt := range []struct {
		text string
		want error
	}{{strings.Repeat("b", 101), ErrTooLarge}, {strings.Repeat("b", 51), storage.ErrContextQuota}, {"", ErrInvalid}, {"\xff", ErrInvalid}} {
		if _, err := store.Put(context.Background(), owner, Source{CallID: "2", Text: tt.text}); !errors.Is(err, tt.want) {
			t.Fatalf("Put(%d bytes) error = %v, want %v", len(tt.text), err, tt.want)
		}
	}
	// A full session still replays what it holds, and evicts nothing.
	if put(t, store, owner, "1", strings.Repeat("a", 100)) != first {
		t.Fatal("quota failure evicted a live source")
	}
}

func readAll(t *testing.T, store *Store, query Query, budget int64) []Snippet {
	t.Helper()
	var all []Snippet
	for range 10_000 {
		page, err := store.Search(context.Background(), owner, query)
		if err != nil {
			t.Fatal(err)
		}
		var runes int
		for _, snippet := range page.Snippets {
			if !utf8.ValidString(snippet.Text) {
				t.Fatal("page split a rune")
			}
			runes += utf8.RuneCountInString(snippet.Text)
		}
		if int64(runes) > budget*4 {
			t.Fatalf("page has %d runes, over %d tokens", runes, budget)
		}
		all = append(all, page.Snippets...)
		if page.Next == "" {
			return all
		}
		query.Cursor = page.Next
	}
	t.Fatal("pagination did not finish")
	return nil
}

func TestSearchMiddleAndPage(t *testing.T) {
	ctx := context.Background()
	for _, budget := range []int64{1024, 50} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			store, _, _ := openStore(t, config.ContextManagerConfig{SearchTokens: &budget})
			var b strings.Builder
			for line := 1; line <= 3000; line++ {
				switch line {
				case 1500:
					b.WriteString("panic in pkg.handle_timeout_ms(ctx) => ERR-4417\n")
				case 2000:
					b.WriteString(strings.Repeat("héllo→", 2000) + "\n")
				case 2500:
					b.WriteString("## Unrelated heading\n")
				default:
					fmt.Fprintf(&b, "line %d ok handle timeout\n", line)
				}
			}
			text := b.String()
			handle := put(t, store, owner, "call", text)

			for _, query := range []string{"handle_timeout_ms", "pkg.handle_timeout_ms(ctx)", "ERR-4417", "=>"} {
				page, err := store.Search(ctx, owner, Query{Queries: []string{query}})
				if err != nil || len(page.Snippets) == 0 {
					t.Fatalf("Search(%q) = %+v, %v", query, page, err)
				}
				hit := page.Snippets[0]
				if hit.Handle != handle || hit.StartLine > 1500 || (budget == 1024 && (hit.EndLine < 1500 || !strings.Contains(hit.Text, query))) {
					t.Fatalf("Search(%q) ranked lines %d-%d first", query, hit.StartLine, hit.EndLine)
				}
			}

			var read strings.Builder
			for _, snippet := range readAll(t, store, Query{Handle: handle}, budget) {
				if want := 1 + strings.Count(read.String(), "\n"); snippet.StartLine != want {
					t.Fatalf("snippet cites line %d, want %d", snippet.StartLine, want)
				}
				read.WriteString(snippet.Text)
			}
			if read.String() != text {
				t.Fatal("paged read does not reproduce the source")
			}

			exact := readAll(t, store, Query{Handle: handle, StartLine: 1499, EndLine: 1500}, budget)
			var lines string
			for _, snippet := range exact {
				lines += snippet.Text
			}
			if want := strings.Join(strings.SplitAfter(text, "\n")[1498:1500], ""); lines != want {
				t.Fatalf("range read = %q, want %q", lines, want)
			}
		})
	}
}

func TestSearchMultipleQueriesAndCursors(t *testing.T) {
	ctx := context.Background()
	store, _, _ := openStore(t, config.ContextManagerConfig{})
	put(t, store, owner, "a", strings.Repeat("alpha filler\n", 600))
	beta := put(t, store, owner, "b", "beta result\n")

	page, err := store.Search(ctx, owner, Query{Queries: []string{"alpha", "beta"}})
	if err != nil || len(page.Snippets) < 2 || page.Snippets[1].Handle != beta || page.Next == "" {
		t.Fatalf("queries were not interleaved: %+v, %v", page, err)
	}
	if page, err := store.Search(ctx, owner, Query{Queries: []string{"absent"}}); err != nil || len(page.Snippets) != 0 || page.Next != "" {
		t.Fatalf("no match = %+v, %v", page, err)
	}

	for name, query := range map[string]Query{
		"other query": {Queries: []string{"alpha"}, Cursor: page.Next},
		"garbage":     {Queries: []string{"alpha", "beta"}, Cursor: "%%%"},
	} {
		if _, err := store.Search(ctx, owner, query); !errors.Is(err, ErrCursor) {
			t.Fatalf("%s cursor error = %v", name, err)
		}
	}
	put(t, store, owner, "c", "alpha again\n")
	if _, err := store.Search(ctx, owner, Query{Queries: []string{"alpha", "beta"}, Cursor: page.Next}); !errors.Is(err, ErrCursor) {
		t.Fatalf("stale cursor error = %v", err)
	}
	for _, query := range []Query{{}, {Queries: []string{" "}}, {Handle: beta, StartLine: 3, EndLine: 2}, {Handle: beta, StartLine: -1}, {Queries: []string{"beta"}, StartLine: 1}} {
		if _, err := store.Search(ctx, owner, query); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Search(%+v) error = %v", query, err)
		}
	}
}
