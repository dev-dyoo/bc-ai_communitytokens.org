package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// The hero of the day (ADR 0083). hero_days holds each turn: the day in Vancouver, the box and when it
// was picked. A box that steps down on its day leaves its row, so the next one's row stands beside it,
// and the day's hero is the first of them that may be shown.

// HeroSeen is how recently a box must have been connected to be picked.
const HeroSeen = 24 * time.Hour

// featured says a box b may stand on the front page as hero: enrolled, switched on, not taken off by the
// steward, and no test box.
const featured = `b.disabled=0 AND b.switched_off=0 AND b.feature_off=0 AND substr(b.name,1,5)<>'test-'`

const (
	sqlDayHero = `SELECT b.name FROM hero_days h JOIN boxes b ON b.name=h.box WHERE h.day=? AND ` + featured + `
ORDER BY h.picked_at, h.rowid LIMIT 1`
	// sqlPickDayHero is one statement, so processes that pick at once on one file agree. A box that never
	// had a turn has waited since it joined.
	sqlPickDayHero = `INSERT INTO hero_days(day,box,picked_at) SELECT ?, b.name, ? FROM boxes b WHERE ` + featured + `
AND NOT EXISTS (` + sqlDayHero + `)
AND EXISTS (SELECT 1 FROM connections c WHERE c.box=b.name AND (c.disconnected_at IS NULL OR c.disconnected_at>?))
AND ` + sqlHasCounted + `
ORDER BY COALESCE((SELECT MAX(h.picked_at) FROM hero_days h WHERE h.box=b.name), b.created_at), b.name LIMIT 1`
)

// SetBoxFeatureOff records whether the steward has the box off the front page: the hero of the day, the
// windows and the lines. Its card and its Hero Profile stay either way. sql.ErrNoRows if unknown.
func (s *Store) SetBoxFeatureOff(ctx context.Context, name string, off bool) error {
	return noRows(s.db.ExecContext(ctx, `UPDATE boxes SET feature_off=? WHERE name=?`, off, name))
}

// DayHero is the box that is hero of day, "" while there is none.
func (s *Store) DayHero(ctx context.Context, day string) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, sqlDayHero, day).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return name, err
}

// PickDayHero gives day to the box that has waited longest since its last turn, or since it joined, and
// reports whether it did. It picks among the featured boxes that have answered a call for somebody else
// and were connected in the HeroSeen before now, and leaves a day that has a hero as it is.
func (s *Store) PickDayHero(ctx context.Context, day string, now time.Time) (bool, error) {
	n, err := rowsAffected(s.db.ExecContext(ctx, sqlPickDayHero, day, now.Unix(), day, now.Add(-HeroSeen).Unix()))
	return n > 0, err
}
