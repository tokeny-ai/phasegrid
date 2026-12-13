package db

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// TryAcquireLease claims or renews the named phg_job_leases row for holder until now+ttl and reports
// whether holder owns the lease afterwards. A lease held by another holder is only taken over once it
// has expired, so at most one process runs a leased background job at a time on SQLite and MySQL alike.
// It always runs on the write pool outside any caller transaction so the claim is visible immediately.
func (b *DBBundle) TryAcquireLease(ctx context.Context, name, holder string, ttl time.Duration) (bool, error) {
	if name == "" || holder == "" || ttl <= 0 {
		return false, fmt.Errorf("db: lease name, holder and positive ttl are required")
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs < 1 {
		ttlMs = 1
	}
	nowMs := time.Now().UTC().UnixMilli()
	expMs := nowMs + ttlMs

	// Renewal / takeover is a single conditional UPDATE, which is atomic on both engines.
	res, err := b.writePool.ExecContext(ctx, b.rebind(
		`UPDATE phg_job_leases SET holder = ?, expires_at_ms = ? WHERE name = ? AND (holder = ? OR expires_at_ms <= ?)`),
		holder, expMs, name, holder, nowMs)
	if err != nil {
		return false, b.normalizeErr(err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return true, nil
	}

	// First claim: the primary key makes concurrent inserts race-safe.
	if _, err := b.writePool.ExecContext(ctx, b.rebind(
		`INSERT INTO phg_job_leases (name, holder, expires_at_ms) VALUES (?, ?, ?)`), name, holder, expMs); err != nil {
		err = b.normalizeErr(err)
		if !IsUniqueConflict(err) {
			return false, err
		}
		// MySQL reports 0 affected rows when the UPDATE matched but changed nothing (same holder renewing
		// within the same millisecond), so confirm ownership from the row itself.
		var curHolder string
		var curExp int64
		if qErr := b.writePool.QueryRowContext(ctx, b.rebind(
			`SELECT holder, expires_at_ms FROM phg_job_leases WHERE name = ?`), name).Scan(&curHolder, &curExp); qErr != nil {
			if errors.Is(qErr, ErrNoRows) {
				return false, nil
			}
			return false, b.normalizeErr(qErr)
		}
		return curHolder == holder && curExp > nowMs, nil
	}
	return true, nil
}

// ReleaseLease expires the named lease if holder still owns it, letting another process claim it at once.
func (b *DBBundle) ReleaseLease(ctx context.Context, name, holder string) error {
	_, err := b.writePool.ExecContext(ctx, b.rebind(
		`UPDATE phg_job_leases SET expires_at_ms = 0 WHERE name = ? AND holder = ?`), name, holder)
	return b.normalizeErr(err)
}
