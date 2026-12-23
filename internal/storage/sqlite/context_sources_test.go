package sqlite

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/migrations"
)

func testContextSource() storage.ContextSource {
	return storage.ContextSource{CallID: "call", Text: "one\ntwo\n", Chunks: []storage.ContextChunk{
		{StartLine: 1, EndLine: 1, Text: "one\n"}, {StartLine: 2, EndLine: 2, Text: "two\n"},
	}}
}

func TestContextSourcesUpgradeFrom012(t *testing.T) {
	path := filepath.Join(t.TempDir(), "router.db")
	old := fstest.MapFS{}
	names, err := fs.Glob(migrations.Files, "0*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name < "013" {
			body, err := migrations.Files.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			old[name] = &fstest.MapFile{Data: body}
		}
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), legacy, old); err != nil {
		t.Fatal(err)
	}
	assertCount(t, legacy, "schema_migrations", 12)
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t, path)
	assertCount(t, db.SQL(), "schema_migrations", 13)
	assertCount(t, db.SQL(), "context_sources", 0)
}

func TestContextSourceRollsBackAndSerializesInserts(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "router.db"))
	scope := storage.ContextScope{ClientID: "client", Workspace: "workspace", Session: "session"}
	now := time.Now()

	// Failing on the second chunk must leave neither the source nor the first.
	if _, err := db.SQL().Exec(`CREATE TRIGGER fail_chunk BEFORE INSERT ON context_source_chunks
		WHEN NEW.position = 1 BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if handle, err := db.PutContextSource(ctx, scope, testContextSource(), 1000, now, now.Add(time.Hour)); err == nil || handle != "" {
		t.Fatalf("failed write published %q, %v", handle, err)
	}
	assertCount(t, db.SQL(), "context_sources", 0)
	assertCount(t, db.SQL(), "context_source_chunks", 0)
	if _, err := db.SQL().Exec("DROP TRIGGER fail_chunk"); err != nil {
		t.Fatal(err)
	}

	handles := make([]string, 8)
	var wg sync.WaitGroup
	for i := range handles {
		wg.Go(func() {
			var err error
			if handles[i], err = db.PutContextSource(ctx, scope, testContextSource(), 1000, now, now.Add(time.Hour)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, handle := range handles {
		if handle == "" || handle != handles[0] {
			t.Fatalf("concurrent inserts returned %v", handles)
		}
	}
	assertCount(t, db.SQL(), "context_sources", 1)

	if count, err := db.DeleteExpiredContextSources(ctx, now.Add(time.Hour)); err != nil || count != 1 {
		t.Fatalf("expired %d sources, %v", count, err)
	}
	assertCount(t, db.SQL(), "context_source_chunks", 0)
}
