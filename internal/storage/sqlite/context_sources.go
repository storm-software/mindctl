package sqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/storage"
)

const contextScopeWhere = " client_id = ? AND workspace_key = ? AND session_key = ?"

// contextScopeArgs hashes the workspace and session. The hash is unkeyed so
// rotating the encryption key does not orphan live handles.
func contextScopeArgs(scope storage.ContextScope) []any {
	hash := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:])
	}
	return []any{scope.ClientID, hash(scope.Workspace), hash(scope.Session)}
}

// PutContextSource stores source until expires and returns its handle. The same
// call and text in the same scope renews and returns the existing handle. New
// sources that would take the scope over maxBytes fail with
// storage.ErrContextQuota; live sources are never evicted.
func (db *DB) PutContextSource(ctx context.Context, scope storage.ContextScope, source storage.ContextSource, maxBytes int64, now, expires time.Time) (string, error) {
	// The length prefix keeps call IDs and text from running together.
	dedup := db.keyring.Digest(fmt.Appendf(nil, "%d:%s%s", len(source.CallID), source.CallID, source.Text))
	owner := contextScopeArgs(scope)
	var handle string
	err := inTransaction(ctx, db.db, true, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, "DELETE FROM context_sources WHERE expires_at <= ?", now.UnixNano()); err != nil {
			return failure("expire context sources", err)
		}
		err := conn.QueryRowContext(ctx, `UPDATE context_sources SET expires_at = MAX(expires_at, ?)
			WHERE`+contextScopeWhere+` AND dedup_key = ? RETURNING handle`,
			append(append([]any{expires.UnixNano()}, owner...), dedup)...).Scan(&handle)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return failure("renew context source", err)
		}
		var live int64
		if err := conn.QueryRowContext(ctx, "SELECT COALESCE(SUM(bytes), 0) FROM context_sources WHERE"+contextScopeWhere, owner...).Scan(&live); err != nil {
			return failure("measure context sources", err)
		}
		if live+int64(len(source.Text)) > maxBytes {
			return storage.ErrContextQuota
		}
		handle = "ctx_" + rand.Text()
		if _, err := conn.ExecContext(ctx, `INSERT INTO context_sources
			(handle, client_id, workspace_key, session_key, dedup_key, bytes, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			append(append([]any{handle}, owner...), dedup, len(source.Text), now.UnixNano(), expires.UnixNano())...); err != nil {
			return failure("insert context source", err)
		}
		for position, chunk := range source.Chunks {
			envelope, err := db.keyring.Encrypt([]byte(chunk.Text))
			if err != nil {
				return failure("encrypt context chunk", err)
			}
			if _, err := conn.ExecContext(ctx, `INSERT INTO context_source_chunks
				(handle, position, start_line, end_line, key_id, version, nonce, ciphertext) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				handle, position, chunk.StartLine, chunk.EndLine, envelope.KeyID, envelope.Version, envelope.Nonce, envelope.Ciphertext); err != nil {
				return failure("insert context chunk", err)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return handle, nil
}

// ReadContextSources decrypts the scope's live sources, oldest first, or only
// handle when it is set. A handle that is expired, unknown or owned by another
// scope returns storage.ErrNotFound.
func (db *DB) ReadContextSources(ctx context.Context, scope storage.ContextScope, handle string, now time.Time) ([]storage.StoredContextSource, error) {
	query := `SELECT s.handle, c.start_line, c.end_line, c.key_id, c.version, c.nonce, c.ciphertext
		FROM context_sources s JOIN context_source_chunks c ON c.handle = s.handle
		WHERE` + contextScopeWhere + " AND s.expires_at > ?"
	args := append(contextScopeArgs(scope), now.UnixNano())
	if handle != "" {
		query += " AND s.handle = ?"
		args = append(args, handle)
	}
	rows, err := db.db.QueryContext(ctx, query+" ORDER BY s.created_at, s.handle, c.position", args...)
	if err != nil {
		return nil, failure("read context sources", err)
	}
	defer rows.Close()
	var sources []storage.StoredContextSource
	for rows.Next() {
		var id string
		var chunk storage.ContextChunk
		var envelope contentcrypto.Envelope
		if err := rows.Scan(&id, &chunk.StartLine, &chunk.EndLine, &envelope.KeyID, &envelope.Version, &envelope.Nonce, &envelope.Ciphertext); err != nil {
			return nil, failure("decode context chunk", err)
		}
		plain, err := db.keyring.Decrypt(envelope)
		if err != nil {
			return nil, failure("decrypt context chunk", err)
		}
		chunk.Text = string(plain)
		if len(sources) == 0 || sources[len(sources)-1].Handle != id {
			sources = append(sources, storage.StoredContextSource{Handle: id})
		}
		last := &sources[len(sources)-1]
		last.Chunks = append(last.Chunks, chunk)
	}
	if err := rows.Err(); err != nil {
		return nil, failure("iterate context sources", err)
	}
	if handle != "" && len(sources) == 0 {
		return nil, storage.ErrNotFound
	}
	return sources, nil
}

// DeleteContextSources deletes handle, or every source in the scope when handle
// is empty. An unknown handle returns storage.ErrNotFound.
func (db *DB) DeleteContextSources(ctx context.Context, scope storage.ContextScope, handle string) error {
	query, args := "DELETE FROM context_sources WHERE"+contextScopeWhere, contextScopeArgs(scope)
	if handle != "" {
		query += " AND handle = ?"
		args = append(args, handle)
	}
	count, err := db.deleteContextSources(ctx, query, args...)
	if err == nil && handle != "" && count == 0 {
		return storage.ErrNotFound
	}
	return err
}

// DeleteContextWorkspace deletes the client's sources in the scope's workspace,
// whatever session stored them.
func (db *DB) DeleteContextWorkspace(ctx context.Context, scope storage.ContextScope) error {
	_, err := db.deleteContextSources(ctx, "DELETE FROM context_sources WHERE client_id = ? AND workspace_key = ?", contextScopeArgs(scope)[:2]...)
	return err
}

// ContextSourceStats counts the scope's live sources and their text bytes.
func (db *DB) ContextSourceStats(ctx context.Context, scope storage.ContextScope, now time.Time) (sources, bytes int64, err error) {
	err = db.db.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(SUM(bytes), 0) FROM context_sources WHERE"+contextScopeWhere+" AND expires_at > ?",
		append(contextScopeArgs(scope), now.UnixNano())...).Scan(&sources, &bytes)
	if err != nil {
		return 0, 0, failure("measure context sources", err)
	}
	return sources, bytes, nil
}

// DeleteExpiredContextSources deletes sources that expired at or before now and
// returns the count.
func (db *DB) DeleteExpiredContextSources(ctx context.Context, now time.Time) (int64, error) {
	return db.deleteContextSources(ctx, "DELETE FROM context_sources WHERE expires_at <= ?", now.UnixNano())
}

func (db *DB) deleteContextSources(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := db.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, failure("delete context sources", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, failure("count deleted context sources", err)
	}
	return count, nil
}
