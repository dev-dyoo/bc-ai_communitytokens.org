package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The invites that the owners of boxes make (ADR 0086). They have a table of their own beside the
// steward's: a gateway rolled back to the release before knows none of them, so it refuses them all and
// never takes one that ended.

// The steward's numbers, in the settings table; admin owner-invites sets them. The store reads them
// inside the transactions that make and use an invite, so 0 places turns every owner's invite off at
// once.
const (
	SettingOwnerInvites    = "owner_invites"     // places a box has for invites; 0 turns them off
	SettingOwnerInviteDays = "owner_invite_days" // days a new invite works
	// SettingOwnerInviteBoxes is how many boxes the owners' invites together bring in 24 hours. Every box
	// they bring may invite in turn, so the places alone hold back one owner and never a chain of them.
	SettingOwnerInviteBoxes = "owner_invite_boxes"

	DefaultOwnerInvites     = 3
	DefaultOwnerInviteDays  = 30
	DefaultOwnerInviteBoxes = 50
	MaxOwnerInvites         = 100
	MaxOwnerInviteDays      = 365
	MaxOwnerInviteBoxes     = 10000
)

// InviteNumbers are the steward's numbers.
type InviteNumbers struct{ Places, Days, BoxesADay int }

// Why an owner's invite cannot be made or used.
var (
	ErrInviteEnded    = errors.New("invite was taken back or its time is over")
	ErrInvitesOff     = errors.New("owners' invites are off on this gateway")
	ErrInvitesStopped = errors.New("the steward stopped this box's invites")
	ErrInvitesNoCall  = errors.New("the box has answered no call for another key")
	ErrInvitesFull    = errors.New("every place for an invite is taken")
	ErrInvitesToday   = errors.New("owners' invites brought as many boxes in 24 hours as they may")
)

// OwnerInvite is an invite that the owner of the box Inviter made. Code is its SHA-256.
type OwnerInvite struct {
	Code, Inviter     string
	CreatedAt, EndsAt time.Time
}

// Ref names the invite and tells nothing of its code: the first 12 hex digits of the hash.
func (i OwnerInvite) Ref() string { return InviteRef(i.Code) }

// InviteRef is the name of an invite whose code hashes to code: what the pages, the admin commands and
// the log call it.
func InviteRef(code string) string { return code[:min(refLen, len(code))] }

const refLen = 12

// sqlFirstCall is when the box b first answered a call for another key, as the badge rules count calls,
// in Unix milliseconds; NULL while it has not. It reads that box's own calls in order up to the first
// that counts, and none of them when the running totals hold no counted call.
const sqlFirstCall = `CASE WHEN ` + sqlHasCounted + ` THEN (SELECT e.ts FROM events e INDEXED BY events_box_kind_ts CROSS JOIN usage u ON u.id=e.ref
WHERE e.box=b.name AND e.kind='call' AND ` + sqlCountedRow + ` ORDER BY e.ts, e.id LIMIT 1) END`

// An invite belongs to the box that made it and to no later holder of that box's name: it keeps the
// time that box was made (inviter_since). That tells the holders apart whoever took the box off, a
// release that knows no invites included.
const (
	// sqlInviteOpen says that the owner's invite i can still be used at the time of its parameter: it is
	// unused, was not ended, and the box and the owner key behind it are both in force.
	sqlInviteOpen = `i.used_at IS NULL AND i.ended_at IS NULL AND i.expires_at>?
AND EXISTS(SELECT 1 FROM boxes o JOIN keys k ON k.id=o.owner_key_id WHERE o.name=i.inviter AND o.created_at=i.inviter_since AND o.disabled=0 AND k.disabled=0)`
	// sqlInvitesOf has the invites i that the box r made.
	sqlInvitesOf = `boxes r JOIN owner_invites i ON i.inviter=r.name AND i.inviter_since=r.created_at`
	// sqlInviteBox joins the box b that the used invite i brought, unless it is disabled. A box made by an
	// invite has the time the invite was used, so a later holder of the name is another box.
	sqlInviteBox = `LEFT JOIN boxes b ON b.name=i.box AND b.created_at=i.used_at AND b.disabled=0`
)

// rowQuerier is a *sql.DB or a *sql.Tx.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InviteStanding is what a box may do with invites now.
type InviteStanding struct {
	InviteNumbers
	Held     int  // places taken: open invites, and new boxes that have yet to answer a call for another key
	Stopped  bool // the steward took this box's right away
	Answered bool // the box itself has answered a call for another key
}

// Refusal is why the box may make no invite now, nil when it may.
func (s InviteStanding) Refusal() error {
	switch {
	case s.Places == 0:
		return ErrInvitesOff
	case s.Stopped:
		return ErrInvitesStopped
	case !s.Answered:
		return ErrInvitesNoCall
	case s.Held >= s.Places:
		return ErrInvitesFull
	}
	return nil
}

// More is how many invites the box may make now.
func (s InviteStanding) More() int {
	if s.Refusal() != nil {
		return 0
	}
	return s.Places - s.Held
}

// OwnerInviteNumbers returns the steward's numbers, the defaults for those never set.
func (s *Store) OwnerInviteNumbers(ctx context.Context) (InviteNumbers, error) {
	return inviteNumbers(ctx, s.db)
}

func inviteNumbers(ctx context.Context, q rowQuerier) (InviteNumbers, error) {
	out := InviteNumbers{DefaultOwnerInvites, DefaultOwnerInviteDays, DefaultOwnerInviteBoxes}
	for _, n := range []struct {
		name  string
		to    *int
		least int
	}{{SettingOwnerInvites, &out.Places, 0}, {SettingOwnerInviteDays, &out.Days, 1}, {SettingOwnerInviteBoxes, &out.BoxesADay, 1}} {
		var v string
		err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE name=?`, n.name).Scan(&v)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if set, err := strconv.Atoi(v); err == nil && set >= n.least {
			*n.to = set
		}
	}
	return out, nil
}

// inviteStanding reads box's standing; sql.ErrNoRows when the box is unknown or disabled.
func inviteStanding(ctx context.Context, q rowQuerier, box string, now time.Time) (InviteStanding, error) {
	var st InviteStanding
	var err error
	if st.InviteNumbers, err = inviteNumbers(ctx, q); err != nil {
		return st, err
	}
	if err := q.QueryRowContext(ctx, `SELECT b.invites_off, `+sqlFirstCall+` IS NOT NULL FROM boxes b WHERE b.name=? AND b.disabled=0`,
		box).Scan(&st.Stopped, &st.Answered); err != nil {
		return st, err
	}
	err = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+sqlInvitesOf+` `+sqlInviteBox+` WHERE r.name=? AND ((`+sqlInviteOpen+`)
OR (b.name IS NOT NULL AND `+sqlFirstCall+` IS NULL))`, box, now.Unix()).Scan(&st.Held)
	return st, err
}

// CreateOwnerInvite makes the invite whose code hashes to code for the box inviter, and returns it with
// the box's standing after it. In that one transaction it checks that ownerKeyID is still the box's owner
// key, in force, and that the box may make one more, so requests at the same moment make no more than the
// places there are. Errors: sql.ErrNoRows when the box is gone or disabled, or the key is, or the box has
// another owner key, and Refusal's.
func (s *Store) CreateOwnerInvite(ctx context.Context, code, inviter, ownerKeyID string, now time.Time) (OwnerInvite, InviteStanding, error) {
	fail := func(err error) (OwnerInvite, InviteStanding, error) { return OwnerInvite{}, InviteStanding{}, err }
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM boxes b JOIN keys k ON k.id=b.owner_key_id
WHERE b.name=? AND b.owner_key_id=? AND b.disabled=0 AND k.disabled=0)`,
		inviter, ownerKeyID).Scan(&held); err != nil {
		return fail(err)
	}
	if !held {
		return fail(sql.ErrNoRows)
	}
	st, err := inviteStanding(ctx, tx, inviter, now)
	if err != nil {
		return fail(err)
	}
	if err := st.Refusal(); err != nil {
		return OwnerInvite{}, st, err
	}
	made := time.Unix(now.Unix(), 0).UTC()
	inv := OwnerInvite{Code: code, Inviter: inviter, CreatedAt: made, EndsAt: made.Add(time.Duration(st.Days) * 24 * time.Hour)}
	if _, err := tx.ExecContext(ctx, `INSERT INTO owner_invites(code,inviter,inviter_since,created_at,expires_at)
SELECT ?,name,created_at,?,? FROM boxes WHERE name=?`, inv.Code, inv.CreatedAt.Unix(), inv.EndsAt.Unix(), inv.Inviter); err != nil {
		return fail(err)
	}
	st.Held++
	return inv, st, tx.Commit()
}

// OwnerInviteInviter returns the box whose owner made the invite that hashes to code, while the invite
// can be used. Errors: sql.ErrNoRows for a code that no owner made, ErrInviteUsed, ErrInviteEnded and
// ErrInvitesOff.
func (s *Store) OwnerInviteInviter(ctx context.Context, code string, now time.Time) (string, error) {
	return inviterOf(ctx, s.db, code, now)
}

func inviterOf(ctx context.Context, q rowQuerier, code string, now time.Time) (string, error) {
	var inviter string
	var used, open bool
	if err := q.QueryRowContext(ctx, `SELECT i.inviter, i.used_at IS NOT NULL, `+sqlInviteOpen+` FROM owner_invites i WHERE i.code=?`, now.Unix(), code).
		Scan(&inviter, &used, &open); err != nil {
		return "", err
	}
	n, err := inviteNumbers(ctx, q)
	switch {
	case err != nil:
		return "", err
	case used:
		return "", ErrInviteUsed
	case !open:
		return "", ErrInviteEnded
	case n.Places == 0:
		return "", ErrInvitesOff
	}
	return inviter, nil
}

// OwnerInvitesToday is ErrInvitesToday once the owners' invites have brought as many boxes in the 24
// hours before now as the steward lets them.
func (s *Store) OwnerInvitesToday(ctx context.Context, now time.Time) error {
	return invitesToday(ctx, s.db, now)
}

func invitesToday(ctx context.Context, q rowQuerier, now time.Time) error {
	n, err := inviteNumbers(ctx, q)
	if err != nil {
		return err
	}
	var brought int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM owner_invites WHERE used_at>?`, now.Add(-24*time.Hour).Unix()).Scan(&brought); err != nil {
		return err
	}
	if brought >= n.BoxesADay {
		return ErrInvitesToday
	}
	return nil
}

// useOwnerInvite marks the invite that hashes to code used by the new box, made at now, unless the
// owners' invites have brought the day's boxes.
func useOwnerInvite(ctx context.Context, tx *sql.Tx, code, box string, now time.Time) error {
	if err := invitesToday(ctx, tx, now); err != nil {
		return err
	}
	return changed(tx.ExecContext(ctx, `UPDATE owner_invites SET used_at=?, box=? WHERE code=? AND used_at IS NULL`, now.Unix(), box, code))
}

// TakeBackOwnerInvite ends inviter's open invite that ref names. sql.ErrNoRows when it has none.
func (s *Store) TakeBackOwnerInvite(ctx context.Context, inviter, ref string, now time.Time) error {
	return noRows(s.db.ExecContext(ctx, `UPDATE owner_invites AS i SET ended_at=? WHERE i.inviter=? AND substr(i.code,1,?)=? AND `+sqlInviteOpen,
		now.Unix(), inviter, refLen, ref, now.Unix()))
}

// openInvites counts box's open invites.
func openInvites(ctx context.Context, q rowQuerier, box string, now time.Time) (n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM owner_invites i WHERE i.inviter=? AND `+sqlInviteOpen, box, now.Unix()).Scan(&n)
	return n, err
}

// VoidOwnerInvites ends every open invite of box, and returns how many there were and whether the
// steward has stopped the box's invites. sql.ErrNoRows when the box is unknown.
func (s *Store) VoidOwnerInvites(ctx context.Context, box string, now time.Time) (ended int, stopped bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, `SELECT invites_off FROM boxes WHERE name=?`, box).Scan(&stopped); err != nil {
		return 0, false, err
	}
	if ended, err = openInvites(ctx, tx, box, now); err != nil {
		return 0, false, err
	}
	if err := endInvites(ctx, tx, box, now); err != nil {
		return 0, false, err
	}
	return ended, stopped, tx.Commit()
}

// endInvites ends every invite of box that brought nobody yet.
func endInvites(ctx context.Context, tx *sql.Tx, box string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE owner_invites SET ended_at=? WHERE inviter=? AND used_at IS NULL AND ended_at IS NULL`, now.Unix(), box)
	return err
}

// SetInvitesOff takes box's right to make invites away, or gives it back, and returns how many of its
// invites are open: those go on working. sql.ErrNoRows when the box is unknown.
func (s *Store) SetInvitesOff(ctx context.Context, box string, off bool, now time.Time) (open int, err error) {
	if err := noRows(s.db.ExecContext(ctx, `UPDATE boxes SET invites_off=? WHERE name=?`, off, box)); err != nil {
		return 0, err
	}
	return openInvites(ctx, s.db, box, now)
}

// SetBranchInvitesOff is SetInvitesOff for box and every box below it in InviteTree, in one transaction.
// Taking the right away ends their open invites too, or one of those would bring a box that has the
// right. It returns how many boxes it changed and how many invites it ended. sql.ErrNoRows when the
// tree has no such box.
func (s *Store) SetBranchInvitesOff(ctx context.Context, box string, off bool, now time.Time) (boxes, ended int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	branch, err := inviteTree(ctx, tx, box, now)
	if err != nil {
		return 0, 0, err
	}
	for _, b := range branch {
		if b.Left {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE boxes SET invites_off=? WHERE name=?`, off, b.Box); err != nil {
			return 0, 0, err
		}
		boxes++
		if off {
			if err := endInvites(ctx, tx, b.Box, now); err != nil {
				return 0, 0, err
			}
			ended += b.Open
		}
	}
	return boxes, ended, tx.Commit()
}

// Brought is a box that joined through another. WithInvite says it came with an invite that the
// inviter's owner made; otherwise it came with the steward's invite and the inviter's link. Left says
// the box is off the network since: it left, or its name was released.
type Brought struct {
	Box        string
	JoinedAt   time.Time
	WithInvite bool
	FirstCall  *time.Time // when it first answered a call for another key; nil while it has not
	Left       bool
}

// HoldsPlace says that the box takes one of the inviter's places.
func (b Brought) HoldsPlace() bool { return b.WithInvite && !b.Left && b.FirstCall == nil }

// OwnerInvites is what the owner of a box reads of its invites.
type OwnerInvites struct {
	Standing    InviteStanding
	Open        []OwnerInvite // oldest first
	Brought     []Brought     // in the order they joined; a disabled box counts as one that left
	InvitedBy   string        // the box whose owner invited this one; "" when none did
	InviterLeft bool          // that box is gone since, whoever has its name now
}

// ReadOwnerInvites returns box's invites. sql.ErrNoRows when the box is unknown or disabled.
func (s *Store) ReadOwnerInvites(ctx context.Context, box string, now time.Time) (OwnerInvites, error) {
	var out OwnerInvites
	var err error
	if out.Standing, err = inviteStanding(ctx, s.db, box, now); err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT b.referred_by, r.name IS NULL FROM boxes b `+sqlInviterBox+` WHERE b.name=?`, box).
		Scan(&out.InvitedBy, &out.InviterLeft); err != nil {
		return out, err
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		inv := OwnerInvite{Inviter: box}
		var made, ends int64
		if err := rows.Scan(&inv.Code, &made, &ends); err != nil {
			return err
		}
		inv.CreatedAt, inv.EndsAt = time.Unix(made, 0).UTC(), time.Unix(ends, 0).UTC()
		out.Open = append(out.Open, inv)
		return nil
	}, `SELECT i.code, i.created_at, i.expires_at FROM owner_invites i WHERE i.inviter=? AND `+sqlInviteOpen+` ORDER BY i.created_at, i.rowid`,
		box, now.Unix()); err != nil {
		return out, err
	}
	err = scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var b Brought
		var joined int64
		var first sql.NullInt64
		if err := rows.Scan(&b.Box, &joined, &b.WithInvite, &b.Left, &first); err != nil {
			return err
		}
		b.JoinedAt, b.FirstCall = time.Unix(joined, 0).UTC(), msTime(first)
		out.Brought = append(out.Brought, b)
		return nil
	}, `SELECT i.box, i.used_at, 1, b.name IS NULL, `+sqlFirstCall+` FROM `+sqlInvitesOf+` `+sqlInviteBox+` WHERE r.name=? AND i.used_at IS NOT NULL
UNION ALL SELECT b.name, b.created_at, 0, b.disabled, `+sqlFirstCall+` FROM boxes b `+sqlInviterBox+` WHERE r.name=? AND NOT `+sqlCameWithInvite+`
ORDER BY 2, 1`, box, box)
	return out, err
}

const (
	// sqlInviterBox joins the box r that invited b. A box made after b is a later holder of the name.
	sqlInviterBox = `LEFT JOIN boxes r ON r.name=b.referred_by AND r.name<>b.name AND r.created_at<=b.created_at`
	// sqlCameWithInvite says that the box b was made with an owner's invite.
	sqlCameWithInvite = `EXISTS(SELECT 1 FROM owner_invites w WHERE w.box=b.name AND w.used_at=b.created_at)`
)

func msTime(ms sql.NullInt64) *time.Time {
	if !ms.Valid {
		return nil
	}
	t := time.UnixMilli(ms.Int64).UTC()
	return &t
}

// InvitedBox is a box in the steward's reading of who invited whom.
type InvitedBox struct {
	Brought                  // of a box that left, the name, when it joined and whether with an owner's invite
	InvitedBy         string // "" when nobody did, or when the box left and came with no owner's invite
	InviterLeft       bool
	Disabled, Stopped bool
	Open              int // its invites that are open
	Depth             int // how far under the first box of the reading it stands

	id, inviter boxID // inviter is the zero boxID when the reading has no row for it
}

// boxID tells the holders of one name apart, by the time each box was made.
type boxID struct {
	name  string
	since int64
}

// InviteTree returns who invited whom: each box, disabled ones included, ahead of those it brought, in
// the order they joined. With root it returns the box of that name and all below it, for each holder of
// the name that the invites remember; sql.ErrNoRows when there is none. A box that left stays, with what
// the invites say of it, as long as it came with one or made one that was used.
func (s *Store) InviteTree(ctx context.Context, root string, now time.Time) ([]InvitedBox, error) {
	return inviteTree(ctx, s.db, root, now)
}

func inviteTree(ctx context.Context, q querier, root string, now time.Time) ([]InvitedBox, error) {
	all, err := invitedBoxes(ctx, q, now)
	if err != nil {
		return nil, err
	}
	known := map[boxID]bool{}
	for _, b := range all {
		known[b.id] = true
	}
	under := map[boxID][]InvitedBox{} // by inviter; the zero boxID holds the first of each tree
	var first []InvitedBox
	for _, b := range all {
		if !known[b.inviter] {
			b.inviter = boxID{}
		}
		under[b.inviter] = append(under[b.inviter], b)
		if b.Box == root {
			first = append(first, b)
		}
	}
	switch {
	case root == "":
		// Two names released and taken again within one second can stand under each other. The boxes
		// after the trees are those: every other one is written by then.
		first = slices.Concat(under[boxID{}], all)
	case first == nil:
		return nil, sql.ErrNoRows
	}
	var out []InvitedBox
	written := map[boxID]bool{}
	var write func(b InvitedBox, depth int)
	write = func(b InvitedBox, depth int) {
		if written[b.id] {
			return
		}
		written[b.id] = true
		b.Depth = depth
		out = append(out, b)
		for _, u := range under[b.id] {
			write(u, depth+1)
		}
	}
	for _, b := range first {
		write(b, 0)
	}
	return out, nil
}

// sqlInviterLeft says that the box which made the invite i is gone.
const sqlInviterLeft = `NOT EXISTS(SELECT 1 FROM boxes g WHERE g.name=i.inviter AND g.created_at=i.inviter_since)`

// invitedBoxes returns every box, and every box gone since that an owner's invite names, in the order
// they joined.
func invitedBoxes(ctx context.Context, q querier, now time.Time) ([]InvitedBox, error) {
	var out []InvitedBox
	if err := scanRows(ctx, q, func(rows *sql.Rows) error {
		var b InvitedBox
		var first, linkSince, inviteSince sql.NullInt64
		var inviterLeft bool // means nothing for a box that came with no owner's invite
		if err := rows.Scan(&b.Box, &b.id.since, &first, &b.InvitedBy, &linkSince, &inviteSince, &inviterLeft, &b.Disabled, &b.Stopped, &b.Open); err != nil {
			return err
		}
		b.id.name, b.JoinedAt, b.FirstCall = b.Box, time.Unix(b.id.since, 0).UTC(), msTime(first)
		switch b.WithInvite = inviteSince.Valid; {
		case b.WithInvite:
			b.inviter, b.InviterLeft = boxID{b.InvitedBy, inviteSince.Int64}, inviterLeft
		case linkSince.Valid:
			b.inviter = boxID{b.InvitedBy, linkSince.Int64}
		default:
			b.InviterLeft = b.InvitedBy != ""
		}
		out = append(out, b)
		return nil
	}, `SELECT b.name, b.created_at, `+sqlFirstCall+`, b.referred_by, r.created_at, i.inviter_since, `+sqlInviterLeft+`, b.disabled, b.invites_off,
(SELECT COUNT(*) FROM owner_invites i WHERE i.inviter=b.name AND `+sqlInviteOpen+`)
FROM boxes b `+sqlInviterBox+` LEFT JOIN owner_invites i ON i.rowid=(SELECT MAX(w.rowid) FROM owner_invites w WHERE w.box=b.name AND w.used_at=b.created_at)`,
		now.Unix()); err != nil {
		return nil, err
	}
	had := map[boxID]bool{}
	var inviters []InvitedBox
	if err := scanRows(ctx, q, func(rows *sql.Rows) error {
		b := InvitedBox{Brought: Brought{WithInvite: true, Left: true}}
		var gone bool
		if err := rows.Scan(&b.Box, &b.id.since, &b.inviter.name, &b.inviter.since, &b.InviterLeft, &gone); err != nil {
			return err
		}
		b.id.name, b.JoinedAt = b.Box, time.Unix(b.id.since, 0).UTC()
		b.InvitedBy = b.inviter.name
		if gone && !had[b.id] {
			had[b.id] = true
			out = append(out, b)
		}
		if b.InviterLeft {
			inviters = append(inviters, InvitedBox{Brought: Brought{Box: b.InvitedBy, JoinedAt: time.Unix(b.inviter.since, 0).UTC(), Left: true}, id: b.inviter})
		}
		return nil
	}, `SELECT i.box, i.used_at, i.inviter, i.inviter_since, `+sqlInviterLeft+`,
NOT EXISTS(SELECT 1 FROM boxes b WHERE b.name=i.box AND b.created_at=i.used_at) FROM owner_invites i WHERE i.used_at IS NOT NULL ORDER BY i.rowid`); err != nil {
		return nil, err
	}
	for _, b := range inviters { // those that came with no owner's invite themselves
		if !had[b.id] {
			had[b.id] = true
			out = append(out, b)
		}
	}
	slices.SortStableFunc(out, func(a, b InvitedBox) int {
		if c := a.JoinedAt.Compare(b.JoinedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Box, b.Box)
	})
	return out, nil
}
