package sqlite

import (
	"context"
	"database/sql"

	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/storage"
)

// ControlDocuments returns the decrypted bodies of one kind under parent, in
// sequence order.
func (db *DB) ControlDocuments(ctx context.Context, kind, parent string) ([][]byte, error) {
	rows, err := db.db.QueryContext(ctx, `SELECT key_id, version, nonce, ciphertext FROM control_documents
		WHERE kind = ? AND parent = ? ORDER BY seq, id`, kind, parent)
	if err != nil {
		return nil, failure("list control documents", err)
	}
	defer rows.Close()
	var bodies [][]byte
	for rows.Next() {
		var envelope contentcrypto.Envelope
		if err := rows.Scan(&envelope.KeyID, &envelope.Version, &envelope.Nonce, &envelope.Ciphertext); err != nil {
			return nil, failure("decode control document", err)
		}
		body, err := db.keyring.Decrypt(envelope)
		if err != nil {
			return nil, failure("decrypt control document", err)
		}
		bodies = append(bodies, body)
	}
	if err := rows.Err(); err != nil {
		return nil, failure("list control documents", err)
	}
	return bodies, nil
}

// WriteControlDocuments saves documents, and deletes those without a body, in
// one transaction. Deleting a thread also deletes its items.
func (db *DB) WriteControlDocuments(ctx context.Context, documents []storage.ControlDocument) error {
	return inTransaction(ctx, db.db, true, func(conn *sql.Conn) error {
		for _, document := range documents {
			if document.Body == nil {
				if _, err := conn.ExecContext(ctx, "DELETE FROM control_documents WHERE kind = ? AND parent = ? AND id = ?",
					document.Kind, document.Parent, document.ID); err != nil {
					return failure("delete control document", err)
				}
				if document.Kind == "thread" {
					if _, err := conn.ExecContext(ctx, "DELETE FROM control_documents WHERE kind = 'item' AND parent = ?", document.ID); err != nil {
						return failure("delete control items", err)
					}
				}
				continue
			}
			envelope, err := db.keyring.Encrypt(document.Body)
			if err != nil {
				return failure("encrypt control document", err)
			}
			if _, err := conn.ExecContext(ctx, `INSERT INTO control_documents
				(kind, parent, id, seq, updated_at, key_id, version, nonce, ciphertext) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (kind, parent, id) DO UPDATE SET seq = excluded.seq, updated_at = excluded.updated_at,
					key_id = excluded.key_id, version = excluded.version, nonce = excluded.nonce, ciphertext = excluded.ciphertext`,
				document.Kind, document.Parent, document.ID, document.Seq, document.UpdatedAt.UnixNano(),
				envelope.KeyID, envelope.Version, envelope.Nonce, envelope.Ciphertext); err != nil {
				return failure("save control document", err)
			}
		}
		return nil
	})
}

// ClaimScheduleEntry records that an automation starts, and returns false if
// that was recorded before. Claims outlive changes to the task.
func (db *DB) ClaimScheduleEntry(ctx context.Context, claim storage.ScheduleClaim) (bool, error) {
	result, err := db.db.ExecContext(ctx, `INSERT INTO schedule_claims (schedule_id, scope, occurrence, entry_id, claimed_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, claim.ScheduleID, claim.Scope, claim.Occurrence, claim.EntryID, claim.At.UnixNano())
	if err != nil {
		return false, failure("claim scheduled automation", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, failure("claim scheduled automation", err)
	}
	return count == 1, nil
}
