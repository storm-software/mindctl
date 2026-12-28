package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/storm-software/mindctl/internal/limits"
	"github.com/storm-software/mindctl/internal/storage"
)

// RecordLimits keeps the newest observation of each window. Responses finish
// out of order, so an older observation never replaces a newer one.
func (db *DB) RecordLimits(ctx context.Context, provider, accountID string, windows []limits.Window, observed time.Time) error {
	return inTransaction(ctx, db.db, true, func(conn *sql.Conn) error {
		for _, window := range windows {
			var resets int64
			// Within a twentieth of the window it is still the same period.
			length, _ := limits.Length(window.Name)
			if !window.ResetsAt.IsZero() {
				resets = window.ResetsAt.UnixNano()
			}
			if _, err := conn.ExecContext(ctx, `INSERT INTO subscription_limits
				(provider, account_id, name, used_percent, resets_at, observed_at, period) VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (provider, account_id, name) DO UPDATE SET
					used_percent = excluded.used_percent, resets_at = excluded.resets_at, observed_at = excluded.observed_at,
					period = CASE WHEN abs(excluded.resets_at - period) <= ? THEN period ELSE excluded.resets_at END
				WHERE excluded.observed_at >= observed_at`,
				provider, accountID, window.Name, window.UsedPercent, resets, observed.UnixNano(), resets, int64(length/20)); err != nil {
				return failure("record subscription limits", err)
			}
		}
		return nil
	})
}

// Limits returns the latest observation of every window seen since a time, so
// an account no longer in use drops out.
func (db *DB) Limits(ctx context.Context, since time.Time) ([]storage.SubscriptionLimit, error) {
	rows, err := db.db.QueryContext(ctx, `SELECT provider, account_id, name, used_percent, resets_at, observed_at, period
		FROM subscription_limits WHERE observed_at >= ? ORDER BY provider, account_id, name`, since.UnixNano())
	if err != nil {
		return nil, failure("list subscription limits", err)
	}
	defer rows.Close()
	found := []storage.SubscriptionLimit{}
	for rows.Next() {
		var limit storage.SubscriptionLimit
		var resets, observed int64
		if err := rows.Scan(&limit.Provider, &limit.AccountID, &limit.Name, &limit.UsedPercent, &resets, &observed, &limit.Period); err != nil {
			return nil, failure("decode subscription limits", err)
		}
		if resets != 0 {
			at := time.Unix(0, resets).UTC()
			limit.ResetsAt = &at
		}
		limit.ObservedAt = time.Unix(0, observed).UTC()
		found = append(found, limit)
	}
	if err := rows.Err(); err != nil {
		return nil, failure("iterate subscription limits", err)
	}
	return found, nil
}
