package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The states of a ShowcaseEntry. A version is sent as waiting. The steward makes it live, asks for a
// change or declines it. A removal by its maker or the steward makes it removed, and a newer version
// that takes its place makes it replaced.
const (
	EntryWaiting  = "waiting"
	EntryLive     = "live"
	EntryAsk      = "ask"
	EntryDeclined = "declined"
	EntryRemoved  = "removed"
	EntryReplaced = "replaced"
)

// The limits a sent entry can meet, one error each, so that the answer can say which. An entry whose
// name another key holds is ErrShowcaseOwner.
var (
	ErrEntryKeyWaiting     = errors.New("the key has as many entries waiting as it may")
	ErrEntryKeyDay         = errors.New("the key has sent as many entries in 24 hours as it may")
	ErrEntryAddressWaiting = errors.New("the network address has as many entries waiting as it may")
	ErrEntryQueueFull      = errors.New("the showcase queue is full")
	ErrEntryShelfFull      = errors.New("the showcase holds as many live entries as it may")
)

// Two more refusals of a sent entry: its key was disabled, and a new name for an entry that is live.
var (
	ErrEntryKeyDisabled = errors.New("the key is disabled")
	ErrEntryNameKept    = errors.New("a live entry keeps its name")
)

// EntryLimits says how many entries may stand at once: those waiting for a key, those a key sent in
// 24 hours, those waiting from a network address, all that wait, and all that are live.
type EntryLimits struct{ KeyWaiting, KeyDay, AddressWaiting, Waiting, Live int }

// MaxLiveShowcaseEntries is the most entries that are live at once. An approval checks it too, since
// entries sent while there was room can outnumber the room left.
const MaxLiveShowcaseEntries = 500

// DefaultEntryLimits are the limits of docs/design/2026-12-27-showcase-of-games-and-apps-design.md.
var DefaultEntryLimits = EntryLimits{KeyWaiting: 3, KeyDay: 10, AddressWaiting: 5, Waiting: 100, Live: MaxLiveShowcaseEntries}

// ShowcaseEntry is one version of what a maker sent for the showcase. Name is the entry's place in the
// address, and all its versions share it and their KeyID. Kind is the word of its category (web.Kinds).
// Trailer and Shop are two more links, and CreatedWith one line on what the maker used, each empty where the
// maker gave none. Pool is the lime strip, which
// says that community computers play or made it and which an approval alone gives. ClaimsPool is the
// maker's word for it. IP is the network address a version came from, kept while it waits.
type ShowcaseEntry struct {
	Revision, Name, KeyID, Kind, Title, Line, Address, By, Made, State, Reason, IP string
	Trailer, Shop, CreatedWith                                                     string
	Pool, Paid, ClaimsPool                                                         bool
	Cover                                                                          []byte
	CoverType                                                                      string
	SentAt, DecidedAt                                                              time.Time // DecidedAt is zero while the version waits

	// Look and Front are those of a live entry (desk.go). Look.ID is empty when nobody dressed the box, and
	// Look.Cover comes with LiveShowcaseEntry alone.
	Look  ShowcaseLook
	Front ShowcaseFront
	// Premiere is when a live entry got its premiere, zero while it has none (premieres.go).
	Premiere time.Time
}

const (
	// The word of the category stands in category. An older gateway made kind, which takes "game" and "app"
	// alone, and left category empty.
	entryHead = `revision,name,key_id,CASE category WHEN '' THEN kind ELSE category END,trailer,shop,created_with,title,line,address,made_by,`
	entryTail = `,state,reason,ip,pool,paid,claims_pool,cover_type,sent_at,decided_at`
	entryCols = entryHead + `made` + entryTail
	// The lists read a NULL in the cover's place, up to 150 KB a row.
	sqlEntryLists = `SELECT ` + entryCols + `,NULL FROM showcase_entries `
	sqlEntry      = `SELECT ` + entryCols + `,cover FROM showcase_entries `
	// The shelf shows no word of how an entry was made, up to 2,000 letters a row.
	sqlEntryShelf = `SELECT ` + entryHead + `''` + entryTail + `,NULL FROM showcase_entries WHERE state='live' ORDER BY pool DESC, decided_at DESC, name`
)

func scanEntry(row interface{ Scan(...any) error }) (ShowcaseEntry, error) {
	var e ShowcaseEntry
	var sent, decided int64
	if err := row.Scan(&e.Revision, &e.Name, &e.KeyID, &e.Kind, &e.Trailer, &e.Shop, &e.CreatedWith, &e.Title, &e.Line, &e.Address, &e.By, &e.Made, &e.State, &e.Reason,
		&e.IP, &e.Pool, &e.Paid, &e.ClaimsPool, &e.CoverType, &sent, &decided, &e.Cover); err != nil {
		return ShowcaseEntry{}, err
	}
	e.SentAt = time.Unix(0, sent).UTC()
	if decided != 0 {
		e.DecidedAt = time.Unix(0, decided).UTC()
	}
	return e, nil
}

func (s *Store) listEntries(ctx context.Context, query string, args ...any) ([]ShowcaseEntry, error) {
	out := []ShowcaseEntry{}
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		e, err := scanEntry(rows)
		out = append(out, e)
		return err
	}, query, args...)
	return out, err
}

// SendShowcaseEntry puts e in the queue. It takes the place of a version of the same entry that
// waits or was asked to change, and leaves the live one on the shelf. The store sets the state, and
// e's State, Reason, Pool and DecidedAt count for nothing. The name's holder and every limit are
// checked in the transaction that writes the row: ErrEntryKeyDisabled when the key was disabled
// meanwhile, ErrShowcaseOwner when another key sent the name first, whatever became of that entry,
// and one of the ErrEntry errors at a limit.
func (s *Store) SendShowcaseEntry(ctx context.Context, e ShowcaseEntry, lim EntryLimits) error {
	return s.RenameShowcaseEntry(ctx, e, e.Name, lim)
}

// RenameShowcaseEntry is SendShowcaseEntry for an entry that the same key sent before under the name
// old. In the same transaction it removes the version that waits or was asked to change under old,
// which counts toward no limit then. ErrEntryNameKept when a version is live under old, and
// ErrNoRows when none was ever sent.
func (s *Store) RenameShowcaseEntry(ctx context.Context, e ShowcaseEntry, old string, lim EntryLimits) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var disabled int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM keys WHERE id=? AND disabled<>0`, e.KeyID).Scan(&disabled); err != nil {
		return err
	}
	if disabled > 0 {
		return ErrEntryKeyDisabled
	}
	if holder, err := entryHolder(ctx, tx, e.Name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	} else if err == nil && holder != e.KeyID {
		return ErrShowcaseOwner
	}
	if old != e.Name {
		if err := freeEntryName(ctx, tx, old, e.KeyID, e.SentAt); err != nil {
			return err
		}
	}
	// The waiting version that e replaces is left out of the counts, and so is e's own live version.
	for _, l := range []struct {
		full  error
		max   int
		count string
		args  []any
	}{
		{ErrEntryKeyWaiting, lim.KeyWaiting, `state='waiting' AND name<>? AND key_id=?`, []any{e.Name, e.KeyID}},
		{ErrEntryKeyDay, lim.KeyDay, `key_id=? AND sent_at>?`, []any{e.KeyID, e.SentAt.Add(-24 * time.Hour).UnixNano()}},
		{ErrEntryAddressWaiting, lim.AddressWaiting, `state='waiting' AND name<>? AND ip=?`, []any{e.Name, e.IP}},
		{ErrEntryQueueFull, lim.Waiting, `state='waiting' AND name<>?`, []any{e.Name}},
		{ErrEntryShelfFull, lim.Live, `state='live' AND name<>?`, []any{e.Name}},
	} {
		n, err := countEntries(ctx, tx, l.count, l.args...)
		if err != nil {
			return err
		}
		if n >= l.max {
			return l.full
		}
	}
	if err := retireEntries(ctx, tx, EntryReplaced, e.Name, e.SentAt, EntryWaiting, EntryAsk); err != nil && !errors.Is(err, ErrStale) {
		return err
	}
	for _, name := range []string{old, e.Name} { // the maker went on from the steward's decision
		if err := endUndo(ctx, tx, name); err != nil {
			return err
		}
	}
	older := "app" // the nearer of the two words that a gateway reads which a rollback brings back
	if e.Kind == "game" {
		older = "game"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO showcase_entries(revision,name,key_id,kind,category,trailer,shop,created_with,title,line,address,made_by,made,state,ip,paid,claims_pool,
cover,cover_type,sent_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.Revision, e.Name, e.KeyID, older, e.Kind, e.Trailer, e.Shop, e.CreatedWith, e.Title, e.Line, e.Address,
		e.By, e.Made, EntryWaiting, e.IP, e.Paid, e.ClaimsPool, e.Cover, e.CoverType, e.SentAt.UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

// freeEntryName removes what waits or was asked to change under the name that an entry of key had
// until now.
func freeEntryName(ctx context.Context, tx *sql.Tx, name, key string, at time.Time) error {
	holder, err := entryHolder(ctx, tx, name)
	if err != nil {
		return err
	}
	if holder != key {
		return ErrShowcaseOwner
	}
	if n, err := countEntries(ctx, tx, `state='live' AND name=?`, name); err != nil {
		return err
	} else if n > 0 {
		return ErrEntryNameKept
	}
	if err := retireEntries(ctx, tx, EntryRemoved, name, at, EntryWaiting, EntryAsk); !errors.Is(err, ErrStale) {
		return err
	}
	return nil // each version under the old name has its answer already
}

// entryHolder returns the key that holds an entry's name. Rows stay for good, so the name does too.
func entryHolder(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	var key string
	err := tx.QueryRowContext(ctx, `SELECT key_id FROM showcase_entries WHERE name=? LIMIT 1`, name).Scan(&key)
	return key, err
}

func countEntries(ctx context.Context, tx *sql.Tx, where string, args ...any) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM showcase_entries WHERE `+where, args...).Scan(&n)
	return n, err
}

// retireEntries moves the versions of name that are in one of the states from to the state to, and
// drops their covers and network addresses. ErrStale when there is none.
func retireEntries(ctx context.Context, tx *sql.Tx, to, name string, at time.Time, from ...string) error {
	args := []any{to, at.UnixNano(), name}
	for _, state := range from {
		args = append(args, state)
	}
	return changed(tx.ExecContext(ctx, `UPDATE showcase_entries SET state=?, decided_at=?, cover=NULL, cover_type='', ip=''
WHERE name=? AND state IN (?`+strings.Repeat(`,?`, len(from)-1)+`)`, args...))
}

// liveShelf keeps the live entries as they were last read. Every visitor of the showcase asks for them, up
// to 500 rows over the store's one connection, so they are read again only once something changed: changes
// counts what this process wrote, and SQLite's data_version tells of a commit by another one, such as an
// admin command.
type liveShelf struct {
	changes atomic.Int64

	mu    sync.Mutex // held while they are read, so those who come meanwhile share the result
	list  []ShowcaseEntry
	at    time.Time // when list was read, zero before the first time
	seen  [2]int64  // changes and data_version at that time
	reads int
}

// liveShelfAge is how long the list stands without a change. It bounds what a new connection to the
// database costs, since data_version counts for one connection alone.
const liveShelfAge = time.Minute

// LiveShowcaseEntries returns the live entries: those with the strip first, then the newest approval
// first. Their covers and how they were made are left out. Callers share the list and leave it as it is.
func (s *Store) LiveShowcaseEntries(ctx context.Context) ([]ShowcaseEntry, error) {
	l := &s.live
	l.mu.Lock()
	defer l.mu.Unlock()
	now := [2]int64{l.changes.Load()} // before the read, so a change during it brings the next one
	if err := s.db.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&now[1]); err != nil {
		return nil, err
	}
	if now == l.seen && !l.at.IsZero() && time.Since(l.at) < liveShelfAge {
		return l.list, nil
	}
	list, err := s.listEntries(ctx, sqlEntryShelf)
	if err == nil {
		err = s.dress(ctx, list)
	}
	if err != nil {
		return nil, err
	}
	l.list, l.at, l.seen = slices.Clip(list), time.Now(), now
	l.reads++
	return l.list, nil
}

// LiveShowcaseEntry returns the live version of an entry with its cover, or ErrNoRows.
func (s *Store) LiveShowcaseEntry(ctx context.Context, name string) (ShowcaseEntry, error) {
	e, err := scanEntry(s.db.QueryRowContext(ctx, sqlEntry+`WHERE name=? AND state='live'`, name))
	if err != nil {
		return ShowcaseEntry{}, err
	}
	if e.Look, err = s.ShowcaseLookOf(ctx, e.Revision); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ShowcaseEntry{}, err
	}
	var since, until int64
	var big bool
	switch err := s.db.QueryRowContext(ctx, `SELECT since,until,big FROM showcase_features WHERE name=?`, name).Scan(&since, &until, &big); {
	case err == nil:
		e.Front = frontOf(since, until, big)
	case !errors.Is(err, sql.ErrNoRows):
		return ShowcaseEntry{}, err
	}
	switch err := s.db.QueryRowContext(ctx, `SELECT since FROM showcase_premieres WHERE name=?`, name).Scan(&since); {
	case err == nil:
		e.Premiere = time.Unix(0, since).UTC()
	case !errors.Is(err, sql.ErrNoRows):
		return ShowcaseEntry{}, err
	}
	return e, nil
}

// ShowcaseEntryAt returns one version in any state, with its cover while it has one, or ErrNoRows.
func (s *Store) ShowcaseEntryAt(ctx context.Context, revision string) (ShowcaseEntry, error) {
	return scanEntry(s.db.QueryRowContext(ctx, sqlEntry+`WHERE revision=?`, revision))
}

// ShowcaseEntriesOf returns the versions a key sent, the newest first, without their covers. The
// replaced ones are left out.
func (s *Store) ShowcaseEntriesOf(ctx context.Context, keyID string) ([]ShowcaseEntry, error) {
	es, err := s.listEntries(ctx, sqlEntryLists+`WHERE key_id=? AND state<>'replaced' ORDER BY sent_at DESC, rowid DESC`, keyID)
	if err != nil {
		return nil, err
	}
	return es, s.dress(ctx, es)
}

// ShowcaseQueue returns the versions that wait, the oldest first, without their covers.
func (s *Store) ShowcaseQueue(ctx context.Context) ([]ShowcaseEntry, error) {
	return s.listEntries(ctx, sqlEntryLists+`WHERE state='waiting' ORDER BY sent_at, rowid`)
}

// DecideShowcaseEntry makes a version that waits or was asked to change live, ask or declined, and
// returns it as it then stands. A version made live takes the place of the entry's live one in the
// same transaction. It has the strip when pool is true, or when the live one has it at the same
// address, so a new address drops the strip until it is given again. Approving a version that is
// live already gives it the strip when pool is true and changes nothing else.
//
// UndoShowcaseDecision puts back what stood before, for UndoTime.
//
// ErrNoRows for an unknown revision. ErrStale for one that no longer waits for a decision, with the
// entry's waiting version when there is one. ErrEntryShelfFull when a new entry finds the shelf full.
func (s *Store) DecideShowcaseEntry(ctx context.Context, revision, state, reason string, pool bool, at time.Time) (ShowcaseEntry, error) {
	defer s.live.changes.Add(1) // after the commit
	if state != EntryLive && state != EntryAsk && state != EntryDeclined {
		return ShowcaseEntry{}, fmt.Errorf("%q is no decision on a showcase entry", state)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ShowcaseEntry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	e, err := scanEntry(tx.QueryRowContext(ctx, sqlEntry+`WHERE revision=?`, revision))
	if err != nil {
		return ShowcaseEntry{}, err
	}
	switch {
	case e.State == EntryLive && state == EntryLive:
		if e.Pool || !pool {
			return e, nil
		}
		if err := keepUndo(ctx, tx, e.Name, revision, e.Title, "strip", at); err != nil {
			return ShowcaseEntry{}, err
		}
		e.Pool = true
	case e.State != EntryWaiting && e.State != EntryAsk:
		waiting, err := scanEntry(tx.QueryRowContext(ctx, sqlEntryLists+`WHERE name=? AND state='waiting'`, e.Name))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ShowcaseEntry{}, err
		}
		return waiting, ErrStale
	default:
		if err := keepUndo(ctx, tx, e.Name, revision, e.Title, state, at); err != nil {
			return ShowcaseEntry{}, err
		}
		e.State, e.Reason, e.DecidedAt, e.IP, e.Pool = state, reason, at.UTC(), "", false
		if state == EntryDeclined {
			e.Cover, e.CoverType = nil, ""
		}
		if state == EntryLive {
			strip, err := takeShelf(ctx, tx, e, at)
			if err != nil {
				return ShowcaseEntry{}, err
			}
			e.Pool = pool || strip
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE showcase_entries SET state=?, reason=?, pool=?, ip=?, cover=?, cover_type=?, decided_at=? WHERE revision=?`,
		e.State, e.Reason, e.Pool, e.IP, e.Cover, e.CoverType, e.DecidedAt.UnixNano(), revision); err != nil {
		return ShowcaseEntry{}, err
	}
	return e, tx.Commit()
}

// takeShelf makes room for e as the live version of its entry. It retires the live one and reports
// whether e keeps its strip, or checks that the shelf has room when there is none.
func takeShelf(ctx context.Context, tx *sql.Tx, e ShowcaseEntry, at time.Time) (bool, error) {
	live, err := scanEntry(tx.QueryRowContext(ctx, sqlEntryLists+`WHERE name=? AND state='live'`, e.Name))
	if errors.Is(err, sql.ErrNoRows) {
		n, err := countEntries(ctx, tx, `state='live'`)
		if err == nil && n >= MaxLiveShowcaseEntries {
			err = ErrEntryShelfFull
		}
		return false, err
	}
	if err != nil {
		return false, err
	}
	return live.Pool && live.Address == e.Address, retireEntries(ctx, tx, EntryReplaced, e.Name, at, EntryLive)
}

// RemoveShowcaseEntry takes an entry down: its live version, and one that waits or was asked to
// change. The maker's own key does it, and "" is the steward, so a caller that acts for a maker
// checks that it has a key. ErrShowcaseOwner when another key holds the name, and ErrNoRows when
// there is nothing to take down.
func (s *Store) RemoveShowcaseEntry(ctx context.Context, name, keyID string, at time.Time) error {
	defer s.live.changes.Add(1) // after the commit
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	holder, err := entryHolder(ctx, tx, name)
	if err != nil {
		return err
	}
	if keyID != "" && keyID != holder {
		return ErrShowcaseOwner
	}
	if keyID == "" { // the steward's own removal can be undone, and the maker's goes at once
		var revision, title string
		err := tx.QueryRowContext(ctx, `SELECT revision,title FROM showcase_entries WHERE name=? AND state IN ('live','waiting','ask') ORDER BY state='live' DESC LIMIT 1`, name).Scan(&revision, &title)
		if err == nil {
			err = keepUndo(ctx, tx, name, revision, title, EntryRemoved, at)
		}
		if err != nil {
			return err // ErrNoRows when nothing stands
		}
	} else if err := endUndo(ctx, tx, name); err != nil {
		return err
	}
	if err := retireEntries(ctx, tx, EntryRemoved, name, at, EntryLive, EntryWaiting, EntryAsk); err != nil {
		if errors.Is(err, ErrStale) {
			return sql.ErrNoRows
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM showcase_features WHERE name=?`, name); err != nil {
		return err
	}
	if err := dropLeftovers(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneShowcaseEntries clears the text of the versions that were declined, removed or replaced
// before the time given. Their rows stay with name, key, state and times, so the name stays taken.
func (s *Store) PruneShowcaseEntries(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE showcase_entries SET title='', line='', address='', trailer='', shop='', created_with='', made_by='', made='', reason=''
WHERE state IN ('declined','removed','replaced') AND decided_at<? AND title||line||address||trailer||shop||created_with||made_by||made||reason<>''`, before.UnixNano())
	return err
}
