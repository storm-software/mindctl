package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/storage"
)

// accountsClause matches the attempts of a provider's accounts. Automatic
// routing uses the configured credential and records no account.
func accountsClause(query storage.AccountQuery) (string, []any) {
	marks, args := []string{}, []any{query.Provider}
	for _, id := range query.IDs {
		marks, args = append(marks, "?"), append(args, id)
		if id == "config:"+query.Provider {
			marks = append(marks, "''")
		}
	}
	return "provider = ? AND account_id IN (" + strings.Join(marks, ", ") + ")", args
}

// AccountSpend returns the estimated API cost of an account's requests since a
// time, or why the records since then are not complete. A response that was
// cut off counts at the most it can have cost.
func (db *DB) AccountSpend(ctx context.Context, query storage.AccountQuery, since time.Time) (storage.AccountSpend, error) {
	clause, args := accountsClause(query)
	var spend storage.AccountSpend
	err := inTransaction(ctx, db.db, false, func(conn *sql.Conn) error {
		var created, began, unmetered int64
		if err := conn.QueryRowContext(ctx, `SELECT MIN(applied_at), MAX(CASE WHEN version = '018_usage_coverage.sql' THEN applied_at ELSE 0 END)
			FROM schema_migrations`).Scan(&created, &began); err != nil {
			return failure("read coverage start", err)
		}
		if err := conn.QueryRowContext(ctx, "SELECT COALESCE(MAX(last_at), 0) FROM unmetered_requests WHERE "+clause, args...).Scan(&unmetered); err != nil {
			return failure("read unmetered requests", err)
		}
		var cost, cutOff float64
		var running, unknown, unpriced, unattributed int64
		const ended = "(a.status = 'failed' AND a.unbilled = 0 OR a.status = 'started' AND a.created_at < ?)"
		opened := db.opened.UnixNano()
		if err := conn.QueryRowContext(ctx, `SELECT COALESCE(SUM(s.actual_cost), 0), COALESCE(SUM(a.max_cost * `+ended+`), 0),
			COALESCE(SUM(a.status = 'started' AND a.created_at >= ?), 0), COALESCE(SUM(a.max_cost = 0 AND `+ended+`), 0),
			COALESCE(SUM(a.status = 'succeeded' AND COALESCE(s.priced, 0) = 0), 0), COALESCE(SUM(a.billing = ''), 0)
			FROM provider_attempts a LEFT JOIN attempt_savings s ON s.attempt_id = a.id
			WHERE a.created_at >= ? AND a.billing <> 'subscription' AND a.`+strings.Replace(clause, "AND account_id", "AND a.account_id", 1),
			append([]any{opened, opened, opened, since.UnixNano()}, args...)...).Scan(&cost, &cutOff, &running, &unknown, &unpriced, &unattributed); err != nil {
			return failure("sum account spend", err)
		}
		spend.CutOffMicroUSD = int64(math.Ceil(cutOff * 1e6))
		spend.MicroUSD = int64(math.Round(cost*1e6)) + spend.CutOffMicroUSD
		// A database made in one go never held requests without these records.
		upgraded := began-created > int64(time.Minute)
		switch {
		case upgraded && since.UnixNano() < began || unattributed > 0:
			spend.Uncovered = "complete records begin with the next month."
		case unmetered >= since.UnixNano():
			spend.Uncovered = "some requests were forwarded without a record of their cost."
		case unpriced > 0:
			spend.Uncovered = fmt.Sprintf("%d requests have no reported usage or no configured price.", unpriced)
		case unknown > 0:
			spend.Uncovered = fmt.Sprintf("%d requests were cut off, and their highest cost cannot be estimated.", unknown)
		case running > 0:
			spend.Uncovered = fmt.Sprintf("%d requests have not finished.", running)
		}
		return nil
	})
	return spend, err
}

// LatestAttempt returns when an account's latest request began that may have
// used its allowance, or zero without any.
func (db *DB) LatestAttempt(ctx context.Context, query storage.AccountQuery) (time.Time, error) {
	clause, args := accountsClause(query)
	var latest int64
	if err := db.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(created_at), 0) FROM provider_attempts WHERE unbilled = 0 AND "+clause, args...).Scan(&latest); err != nil {
		return time.Time{}, failure("read latest attempt", err)
	}
	if latest == 0 {
		return time.Time{}, nil
	}
	return time.Unix(0, latest).UTC(), nil
}

// RecordUnmetered notes that an API account served a request whose cost is
// not recorded.
func (db *DB) RecordUnmetered(ctx context.Context, provider, accountID string, at time.Time) error {
	if _, err := db.db.ExecContext(ctx, `INSERT INTO unmetered_requests (provider, account_id, last_at) VALUES (?, ?, ?)
		ON CONFLICT (provider, account_id) DO UPDATE SET last_at = MAX(last_at, excluded.last_at)`, provider, accountID, at.UnixNano()); err != nil {
		return failure("record unmetered request", err)
	}
	return nil
}
