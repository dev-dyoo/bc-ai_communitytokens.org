package store

import (
	"context"
	"database/sql"
	"time"
)

// KeyRateLimit is one key's own call limit, which the operator sets with an end time (admin
// rate-limit --key). Until it ends, it stands in for the gateway-wide pair for that key. Label is
// the key's ledger label, filled by KeyRateLimits.
type KeyRateLimit struct {
	KeyID, Label      string
	PerMinute, PerDay int
	Until, SetAt      time.Time
}

// SetKeyRateLimit stores l as its key's own limit, in place of any earlier one, and deletes every
// limit that ended at or before l.SetAt.
func (s *Store) SetKeyRateLimit(ctx context.Context, l KeyRateLimit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM key_rate_limits WHERE until<=?`, l.SetAt.Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO key_rate_limits(key_id,per_minute,per_day,until,set_at) VALUES(?,?,?,?,?)
ON CONFLICT(key_id) DO UPDATE SET per_minute=excluded.per_minute, per_day=excluded.per_day, until=excluded.until, set_at=excluded.set_at`,
		l.KeyID, l.PerMinute, l.PerDay, l.Until.Unix(), l.SetAt.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearKeyRateLimit deletes the key keyID's own limit, and reports whether one was in force at now.
func (s *Store) ClearKeyRateLimit(ctx context.Context, keyID string, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var inForce bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM key_rate_limits WHERE key_id=? AND until>?)`,
		keyID, now.Unix()).Scan(&inForce); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM key_rate_limits WHERE key_id=?`, keyID); err != nil {
		return false, err
	}
	return inForce, tx.Commit()
}

// KeyRateLimits returns the keys' own limits in force at now, those whose end time is after it, by
// key id, with each key's label. It writes nothing.
func (s *Store) KeyRateLimits(ctx context.Context, now time.Time) ([]KeyRateLimit, error) {
	out := []KeyRateLimit{}
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var l KeyRateLimit
		var until, setAt int64
		if err := rows.Scan(&l.KeyID, &l.Label, &l.PerMinute, &l.PerDay, &until, &setAt); err != nil {
			return err
		}
		l.Until, l.SetAt = time.Unix(until, 0).UTC(), time.Unix(setAt, 0).UTC()
		out = append(out, l)
		return nil
	}, `SELECT l.key_id, COALESCE(k.label,''), l.per_minute, l.per_day, l.until, l.set_at
FROM key_rate_limits l LEFT JOIN keys k ON k.id=l.key_id WHERE l.until>? ORDER BY l.key_id`, now.Unix())
	return out, err
}
