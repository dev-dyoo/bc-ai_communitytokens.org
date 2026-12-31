package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// What the steward's desk keeps beside the entries (ADR 0090): how each box is dressed, which entries
// stand in front, what a decision dropped while it can be undone, and who decided what. All of it stands
// in tables of its own, so an older gateway that a rollback brings back leaves it alone.
const deskSchema = `
CREATE TABLE IF NOT EXISTS showcase_looks (
  revision TEXT PRIMARY KEY, id TEXT NOT NULL, letters TEXT NOT NULL, place TEXT NOT NULL, side INTEGER NOT NULL,
  closer INTEGER NOT NULL, x INTEGER NOT NULL, y INTEGER NOT NULL, cover BLOB NOT NULL, cover_type TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS showcase_features (
  name TEXT PRIMARY KEY, since INTEGER NOT NULL, until INTEGER NOT NULL DEFAULT 0, big INTEGER NOT NULL DEFAULT 0 CHECK (big IN (0,1)));
CREATE TABLE IF NOT EXISTS showcase_undo (
  name TEXT PRIMARY KEY, revision TEXT NOT NULL, title TEXT NOT NULL, act TEXT NOT NULL, at INTEGER NOT NULL,
  since INTEGER, until INTEGER, big INTEGER);
CREATE TABLE IF NOT EXISTS showcase_undo_rows (
  revision TEXT PRIMARY KEY, name TEXT NOT NULL, state TEXT NOT NULL, reason TEXT NOT NULL, ip TEXT NOT NULL,
  pool INTEGER NOT NULL, cover_type TEXT NOT NULL, decided_at INTEGER NOT NULL, cover BLOB);
CREATE TABLE IF NOT EXISTS showcase_alerts (
  revision TEXT PRIMARY KEY, sent_at INTEGER NOT NULL, reminded_at INTEGER);
CREATE TABLE IF NOT EXISTS desk_log (
  at INTEGER NOT NULL, revision TEXT NOT NULL, act TEXT NOT NULL, passkey INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS desk_passkeys (
  id INTEGER PRIMARY KEY AUTOINCREMENT, label TEXT NOT NULL, credential_id BLOB NOT NULL UNIQUE, credential TEXT NOT NULL,
  created_at INTEGER NOT NULL, used_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS desk_sessions (
  hash TEXT PRIMARY KEY, passkey INTEGER NOT NULL, expires_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS desk_codes (
  hash TEXT PRIMARY KEY, label TEXT NOT NULL, expires_at INTEGER NOT NULL);
`

const (
	// UndoTime is how long a decision can be undone. What it dropped is deleted then.
	UndoTime = 30 * time.Minute
	// MaxFront is how many entries stand in front at once.
	MaxFront = 3

	deskLogTime = 400 * 24 * time.Hour
)

var (
	ErrNoUndo    = errors.New("nothing to undo")
	ErrFrontFull = errors.New("as many entries stand in front as may")
)

// ShowcaseLook is how the box of one version is dressed: the lettering of its title and where it stands,
// the number of its side's colour, and the crop, whose middle X, Y counts in hundredths of the picture.
// ID stands in the cover's address. Cover is the front as it is served, drawn from the maker's picture.
type ShowcaseLook struct {
	ID, Letters, Place string
	Side, Closer, X, Y int
	Cover              []byte
	CoverType          string
}

// ShowcaseFront says since when an entry stands in front of the other makers' boxes and until when, zero
// for no end. Big gives it the first place of the landing page.
type ShowcaseFront struct {
	Since, Until time.Time
	Big          bool
}

// At reports whether the entry stands in front at that time.
func (f ShowcaseFront) At(now time.Time) bool {
	return !f.Since.IsZero() && (f.Until.IsZero() || now.Before(f.Until))
}

// ShowcaseUndo is a decision that can be undone. Act is the state it gave, "removed" and "strip" among them.
type ShowcaseUndo struct {
	Name, Revision, Title, Act string
	At, Until                  time.Time
}

// SetShowcaseLook dresses a version that waits, was asked to change or is live. ErrNoRows for an unknown
// revision and ErrStale for one that is gone.
func (s *Store) SetShowcaseLook(ctx context.Context, revision string, l ShowcaseLook) error {
	defer s.live.changes.Add(1) // after the commit
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM showcase_entries WHERE revision=?`, revision).Scan(&state); err != nil {
			return err
		}
		if state != EntryWaiting && state != EntryAsk && state != EntryLive {
			return ErrStale
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO showcase_looks(revision,id,letters,place,side,closer,x,y,cover,cover_type) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			revision, l.ID, l.Letters, l.Place, l.Side, l.Closer, l.X, l.Y, l.Cover, l.CoverType)
		return err
	})
}

// ShowcaseLookOf returns the look of a version, or ErrNoRows for one that was never dressed.
func (s *Store) ShowcaseLookOf(ctx context.Context, revision string) (ShowcaseLook, error) {
	var l ShowcaseLook
	err := s.db.QueryRowContext(ctx, `SELECT id,letters,place,side,closer,x,y,cover,cover_type FROM showcase_looks WHERE revision=?`, revision).
		Scan(&l.ID, &l.Letters, &l.Place, &l.Side, &l.Closer, &l.X, &l.Y, &l.Cover, &l.CoverType)
	return l, err
}

// dress gives the live entries of es their looks, without the covers, their places in front and their premieres.
func (s *Store) dress(ctx context.Context, es []ShowcaseEntry) error {
	looks, fronts, premieres := map[string]ShowcaseLook{}, map[string]ShowcaseFront{}, map[string]time.Time{}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var revision string
		var l ShowcaseLook
		err := rows.Scan(&revision, &l.ID, &l.Letters, &l.Place, &l.Side, &l.Closer, &l.X, &l.Y, &l.CoverType)
		looks[revision] = l
		return err
	}, `SELECT l.revision,l.id,l.letters,l.place,l.side,l.closer,l.x,l.y,l.cover_type FROM showcase_looks l
JOIN showcase_entries e ON e.revision=l.revision WHERE e.state='live'`); err != nil {
		return err
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var name string
		var since, until int64
		var big bool
		err := rows.Scan(&name, &since, &until, &big)
		fronts[name] = frontOf(since, until, big)
		return err
	}, `SELECT name,since,until,big FROM showcase_features`); err != nil {
		return err
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var name string
		var since int64
		err := rows.Scan(&name, &since)
		premieres[name] = time.Unix(0, since).UTC()
		return err
	}, `SELECT name,since FROM showcase_premieres`); err != nil {
		return err
	}
	for i := range es {
		if es[i].State == EntryLive {
			es[i].Look, es[i].Front, es[i].Premiere = looks[es[i].Revision], fronts[es[i].Name], premieres[es[i].Name]
		}
	}
	return nil
}

func frontOf(since, until int64, big bool) ShowcaseFront {
	f := ShowcaseFront{Since: time.Unix(0, since).UTC(), Big: big}
	if until != 0 {
		f.Until = time.Unix(0, until).UTC()
	}
	return f
}

func (f ShowcaseFront) untilNano() int64 {
	if f.Until.IsZero() {
		return 0
	}
	return f.Until.UnixNano()
}

// FeatureShowcaseEntry puts a live entry in front from f.Since, or changes how long it stands there. The
// big box is one entry's at a time, so it leaves the one that had it. With premiere the same transaction opens
// the entry with one from f.Since, or leaves the one that it has. ErrNoRows when no version is live, and
// ErrFrontFull when MaxFront others stand in front.
func (s *Store) FeatureShowcaseEntry(ctx context.Context, name string, f ShowcaseFront, premiere bool) error {
	defer s.live.changes.Add(1) // after the commit
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if n, err := countEntries(ctx, tx, `state='live' AND name=?`, name); err != nil {
			return err
		} else if n == 0 {
			return ErrNoRows
		}
		var others int
		if err := dropFronts(ctx, tx); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM showcase_features WHERE name<>? AND (until=0 OR until>?)`, name, f.Since.UnixNano()).Scan(&others); err != nil {
			return err
		}
		if others >= MaxFront {
			return ErrFrontFull
		}
		if f.Big {
			if _, err := tx.ExecContext(ctx, `UPDATE showcase_features SET big=0`); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO showcase_features(name,since,until,big) VALUES(?,?,?,?)`, name, f.Since.UnixNano(), f.untilNano(), f.Big)
		if err == nil && premiere {
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO showcase_premieres(name,since) VALUES(?,?)`, name, f.Since.UnixNano())
		}
		return err
	})
}

// UnfeatureShowcaseEntry stops it, or returns ErrNoRows when the entry stands in no such place.
func (s *Store) UnfeatureShowcaseEntry(ctx context.Context, name string) error {
	defer s.live.changes.Add(1)
	err := changed(s.db.ExecContext(ctx, `DELETE FROM showcase_features WHERE name=?`, name))
	if errors.Is(err, ErrStale) {
		return ErrNoRows
	}
	return err
}

// keepUndo notes the standing versions of an entry as they are, before the steward's decision changes
// them. The newest decision on an entry is the one that can be undone.
func keepUndo(ctx context.Context, tx *sql.Tx, name, revision, title, act string, at time.Time) error {
	if err := endUndo(ctx, tx, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO showcase_undo_rows(revision,name,state,reason,ip,pool,cover_type,decided_at,cover)
SELECT revision,name,state,reason,ip,pool,cover_type,decided_at,cover FROM showcase_entries WHERE name=? AND state IN ('waiting','ask','live')`, name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO showcase_undo(name,revision,title,act,at,since,until,big)
VALUES(?1,?2,?3,?4,?5,(SELECT since FROM showcase_features WHERE name=?1),(SELECT until FROM showcase_features WHERE name=?1),(SELECT big FROM showcase_features WHERE name=?1))`,
		name, revision, title, act, at.UnixNano())
	return err
}

// endUndo forgets what the last decision on an entry dropped, and the looks and premieres that nothing needs now.
func endUndo(ctx context.Context, tx *sql.Tx, name string) error {
	for _, query := range []string{`DELETE FROM showcase_undo WHERE name=?`, `DELETE FROM showcase_undo_rows WHERE name=?`} {
		if _, err := tx.ExecContext(ctx, query, name); err != nil {
			return err
		}
	}
	return dropLeftovers(ctx, tx)
}

// dropLeftovers deletes the looks and the premieres that neither a standing version nor Undo needs.
func dropLeftovers(ctx context.Context, tx *sql.Tx) error {
	if err := dropPremieres(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM showcase_looks WHERE revision NOT IN (SELECT revision FROM showcase_undo_rows)
AND revision NOT IN (SELECT revision FROM showcase_entries WHERE state IN ('waiting','ask','live'))`)
	return err
}

const sqlLostFront = `FROM showcase_features WHERE name NOT IN (SELECT name FROM showcase_entries WHERE state='live')`

// dropFronts ends the places in front of entries that left the shelf: by an Undo, or in an older release, which
// knows of no places.
func dropFronts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE `+sqlLostFront)
	return err
}

// ShowcaseUndos lists the decisions that can be undone at that time, the newest first.
func (s *Store) ShowcaseUndos(ctx context.Context, at time.Time) ([]ShowcaseUndo, error) {
	var out []ShowcaseUndo
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var u ShowcaseUndo
		var nano int64
		err := rows.Scan(&u.Name, &u.Revision, &u.Title, &u.Act, &nano)
		u.At = time.Unix(0, nano).UTC()
		u.Until = u.At.Add(UndoTime)
		out = append(out, u)
		return err
	}, `SELECT name,revision,title,act,at FROM showcase_undo WHERE at>? ORDER BY at DESC, name`, at.Add(-UndoTime).UnixNano())
	return out, err
}

// UndoShowcaseDecision puts back what stood before the steward's last decision on an entry, and returns
// that decision. ErrNoUndo when there was none, its time is over, or the maker did something since.
// ErrEntryShelfFull when an entry that was taken down finds the shelf full.
func (s *Store) UndoShowcaseDecision(ctx context.Context, name string, at time.Time) (ShowcaseUndo, error) {
	defer s.live.changes.Add(1) // after the commit
	u := ShowcaseUndo{Name: name}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var nano int64
		var since, until sql.NullInt64
		var big sql.NullBool
		err := tx.QueryRowContext(ctx, `SELECT revision,title,act,at,since,until,big FROM showcase_undo WHERE name=? AND at>?`, name, at.Add(-UndoTime).UnixNano()).
			Scan(&u.Revision, &u.Title, &u.Act, &nano, &since, &until, &big)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoUndo
		} else if err != nil {
			return err
		}
		u.At = time.Unix(0, nano).UTC()
		u.Until = u.At.Add(UndoTime)
		// Out of the way first: a name has one live version and one that waits.
		if _, err := tx.ExecContext(ctx, `UPDATE showcase_entries SET state='replaced' WHERE revision IN (SELECT revision FROM showcase_undo_rows WHERE name=?)`, name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE showcase_entries SET (state,reason,ip,pool,cover_type,decided_at,cover) =
(SELECT state,reason,ip,pool,cover_type,decided_at,cover FROM showcase_undo_rows r WHERE r.revision=showcase_entries.revision)
WHERE revision IN (SELECT revision FROM showcase_undo_rows WHERE name=?)`, name); err != nil {
			return err
		}
		if n, err := countEntries(ctx, tx, `state='live'`); err != nil {
			return err
		} else if n > MaxLiveShowcaseEntries {
			return ErrEntryShelfFull
		}
		if err := dropFronts(ctx, tx); err != nil {
			return err
		}
		if u.Act == EntryRemoved && since.Valid { // its place in front, while there is one
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO showcase_features(name,since,until,big)
SELECT ?1,?2,?3, ?4 AND NOT EXISTS (SELECT 1 FROM showcase_features WHERE big=1)
WHERE (SELECT COUNT(*) FROM showcase_features WHERE until=0 OR until>?5) < ?6`, name, since.Int64, until.Int64, big.Bool, at.UnixNano(), MaxFront); err != nil {
				return err
			}
		}
		return endUndo(ctx, tx, name)
	})
	if err != nil {
		return ShowcaseUndo{}, err
	}
	return u, nil
}

// ForgetShowcaseUndo deletes what the last decision on an entry dropped before its time is over. ErrNoUndo
// when there is nothing.
func (s *Store) ForgetShowcaseUndo(ctx context.Context, name string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM showcase_undo WHERE name=?`, name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNoUndo
		}
		return endUndo(ctx, tx, name)
	})
}

// PruneDesk deletes what the desk keeps for a time and no longer: what a decision dropped, places in front
// that ended, premieres of entries that are gone, sessions, codes and old lines of the log.
func (s *Store) PruneDesk(ctx context.Context, now time.Time) error {
	at := now.UnixNano()
	undo := now.Add(-UndoTime).UnixNano()
	var stale bool // a look first, since this runs every few seconds and a write takes the lock
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM showcase_undo WHERE at<=?1) OR EXISTS(SELECT 1 FROM showcase_features WHERE until<>0 AND until<=?2)
OR EXISTS(SELECT 1 FROM desk_sessions WHERE expires_at<=?2) OR EXISTS(SELECT 1 FROM desk_codes WHERE expires_at<=?2) OR EXISTS(SELECT 1 FROM desk_log WHERE at<=?3) OR EXISTS(SELECT 1 `+sqlLostFront+`)
OR EXISTS(SELECT 1 `+sqlLostPremiere+`)`,
		undo, at, now.Add(-deskLogTime).UnixNano()).Scan(&stale); err != nil || !stale {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []struct {
			query string
			arg   int64
		}{
			{`DELETE FROM showcase_undo_rows WHERE name IN (SELECT name FROM showcase_undo WHERE at<=?)`, undo},
			{`DELETE FROM showcase_undo WHERE at<=?`, undo},
			{`DELETE FROM showcase_features WHERE until<>0 AND until<=?`, at},
			{`DELETE FROM desk_sessions WHERE expires_at<=?`, at},
			{`DELETE FROM desk_codes WHERE expires_at<=?`, at},
			{`DELETE FROM desk_log WHERE at<=?`, now.Add(-deskLogTime).UnixNano()},
		} {
			if _, err := tx.ExecContext(ctx, q.query, q.arg); err != nil {
				return err
			}
		}
		if err := dropFronts(ctx, tx); err != nil {
			return err
		}
		return dropLeftovers(ctx, tx)
	})
}

// DeskAct is one line of the desk's log. Passkey is the number of the one that opened the desk, and 0 for
// an admin command.
type DeskAct struct {
	At            time.Time
	Revision, Act string
	Passkey       int64
}

// LogDesk adds a line to the desk's log.
func (s *Store) LogDesk(ctx context.Context, a DeskAct) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO desk_log(at,revision,act,passkey) VALUES(?,?,?,?)`, a.At.UnixNano(), a.Revision, a.Act, a.Passkey)
	return err
}

// DeskLog returns the lines since a time, the newest first.
func (s *Store) DeskLog(ctx context.Context, since time.Time) ([]DeskAct, error) {
	var out []DeskAct
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var a DeskAct
		var at int64
		err := rows.Scan(&at, &a.Revision, &a.Act, &a.Passkey)
		a.At = time.Unix(0, at).UTC()
		out = append(out, a)
		return err
	}, `SELECT at,revision,act,passkey FROM desk_log WHERE at>=? ORDER BY at DESC, rowid DESC`, since.UnixNano())
	return out, err
}

// inTx runs do in one transaction, which stands when do returns no error.
func (s *Store) inTx(ctx context.Context, do func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}
