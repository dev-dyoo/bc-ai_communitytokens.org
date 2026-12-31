package store

import (
	"context"
	"database/sql"
	"errors"
)

// A premiere is a page that opens a live entry with a short show, at an address that people share. It has a
// table of its own: the place in front ends after some days, and the address goes on working as long as the
// entry is live. An older gateway leaves the table alone.
const premiereSchema = `
CREATE TABLE IF NOT EXISTS showcase_premieres (
  name TEXT PRIMARY KEY, since INTEGER NOT NULL);
`

// sqlLostPremiere are the premieres of entries that are off the shelf. One that the steward took down keeps
// its own while Undo can bring it back.
const sqlLostPremiere = `FROM showcase_premieres WHERE name NOT IN (SELECT name FROM showcase_entries WHERE state='live')
AND name NOT IN (SELECT name FROM showcase_undo_rows WHERE state='live')`

// EndShowcasePremiere takes an entry's premiere away, and leaves its place in front. ErrNoRows when it has none.
func (s *Store) EndShowcasePremiere(ctx context.Context, name string) error {
	defer s.live.changes.Add(1) // after the commit
	err := changed(s.db.ExecContext(ctx, `DELETE FROM showcase_premieres WHERE name=?`, name))
	if errors.Is(err, ErrStale) {
		return ErrNoRows
	}
	return err
}

func dropPremieres(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE `+sqlLostPremiere)
	return err
}
