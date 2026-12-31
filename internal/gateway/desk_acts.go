package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"time"

	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// stewardStore is what the steward's powers over the showcase reach (ADR 0090): the entries that makers
// sent, how their boxes look, and the log. The desk on the web holds the store through deskStore, which adds
// its own tables and making an invite (ADR 0099), so keys, boxes and settings are out of its reach.
type stewardStore interface {
	ShowcaseQueue(ctx context.Context) ([]store.ShowcaseEntry, error)
	ShowcaseEntryAt(ctx context.Context, revision string) (store.ShowcaseEntry, error)
	LiveShowcaseEntry(ctx context.Context, name string) (store.ShowcaseEntry, error)
	LiveShowcaseEntries(ctx context.Context) ([]store.ShowcaseEntry, error)
	DecideShowcaseEntry(ctx context.Context, revision, state, reason string, pool bool, at time.Time) (store.ShowcaseEntry, error)
	RemoveShowcaseEntry(ctx context.Context, name, keyID string, at time.Time) error
	SetShowcaseLook(ctx context.Context, revision string, l store.ShowcaseLook) error
	ShowcaseLookOf(ctx context.Context, revision string) (store.ShowcaseLook, error)
	FeatureShowcaseEntry(ctx context.Context, name string, f store.ShowcaseFront, premiere bool) error
	UnfeatureShowcaseEntry(ctx context.Context, name string) error
	EndShowcasePremiere(ctx context.Context, name string) error
	ShowcaseUndos(ctx context.Context, at time.Time) ([]store.ShowcaseUndo, error)
	UndoShowcaseDecision(ctx context.Context, name string, at time.Time) (store.ShowcaseUndo, error)
	ForgetShowcaseUndo(ctx context.Context, name string) error
	LogDesk(ctx context.Context, a store.DeskAct) error
	DeskLog(ctx context.Context, since time.Time) ([]store.DeskAct, error)
}

// steward decides on the showcase, for the admin commands and for the desk alike. passkey is the number of
// the one that opened the desk, and 0 in a terminal.
type steward struct {
	st      stewardStore
	now     func() time.Time
	press   *coverPress
	passkey int64
}

// did notes in the desk's log what the steward decided. The decision stands already, so an error says that.
func (s steward) did(ctx context.Context, revision, act string) error {
	if s.passkey != 0 { // the journal of the server; a terminal has its own answer
		logEntry(revision, fmt.Sprintf("%s (desk passkey %d)", act, s.passkey))
	}
	if err := s.st.LogDesk(ctx, store.DeskAct{At: s.now(), Revision: revision, Act: act, Passkey: s.passkey}); err != nil {
		return fmt.Errorf("it is done, and the desk's log could not be written: %w", err)
	}
	return nil
}

// dressed is how the box of a version looks: as the steward chose, or as it starts when chosen is false.
type dressed struct {
	preview.Dress
	chosen bool
}

// dressOf is the look that a version has, or the one that it starts with. A new version of a live entry
// begins with the lettering and the place of the live one, and with its crop and colour too while the
// picture is the same. Everything else is automatic. What shows its cover whole, such as a book or a film,
// starts without our letters, since such a cover nearly always has its title in it.
func (s steward) dressOf(ctx context.Context, e store.ShowcaseEntry) (dressed, error) {
	l, err := s.st.ShowcaseLookOf(ctx, e.Revision)
	if err == nil {
		return dressed{dressFrom(l), true}, nil
	}
	if !errors.Is(err, store.ErrNoRows) {
		return dressed{}, err
	}
	m, _, err := image.Decode(bytes.NewReader(e.Cover))
	if err != nil {
		return dressed{}, fmt.Errorf("the picture of %s cannot be read: %w", e.Revision, err)
	}
	d := preview.Automatic(m, e.Title)
	whole := web.KindOf(e.Kind).Whole()
	if whole {
		d.Letters = preview.None
	}
	live, err := s.st.LiveShowcaseEntry(ctx, e.Name)
	switch {
	case errors.Is(err, store.ErrNoRows):
	case err != nil:
		return dressed{}, err
	case live.Look.ID != "" && live.Revision != e.Revision:
		was := dressFrom(live.Look)
		if bytes.Equal(live.Cover, e.Cover) {
			d.Side, d.Closer, d.X, d.Y = was.Side, was.Closer, was.X, was.Y
		}
		if web.KindOf(live.Kind).Whole() == whole { // a game that was a book gets its title
			d.Letters, d.Place = was.Letters, was.Place
		}
	}
	return dressed{d, false}, nil
}

func dressFrom(l store.ShowcaseLook) preview.Dress {
	return preview.Dress{Letters: l.Letters, Place: l.Place, Side: l.Side, Closer: l.Closer, X: l.X, Y: l.Y}
}

// lookID stands in the cover's address, so it differs for every other look of a version.
func lookID(revision string, d preview.Dress) string { return drawnKey("box", revision, d) }

// drawBox draws the front of a version's box on the press, which the caller holds. A front without
// letters that shows the whole picture is the maker's own.
func drawBox(e store.ShowcaseEntry, d preview.Dress) (cover []byte, ctype string, err error) {
	if len(e.Cover) == 0 {
		return nil, "", errors.New("the picture is gone")
	}
	if d.Plain() || !preview.Lettered(e.Title) && d.Closer == 100 {
		return e.Cover, e.CoverType, nil
	}
	m, _, err := image.Decode(bytes.NewReader(e.Cover))
	if err != nil {
		return nil, "", err
	}
	front, err := d.Front(m, e.Title)
	if err != nil {
		return nil, "", err
	}
	return encodeCover(front, e.CoverType == "image/png")
}

var errDress = errors.New("a box takes a lettering that there is, the title at the top or the foot, a side from 1 to 48, 100 to 160 per cent, and a place from 0 to 100")

// dress draws the box of a version as d says and keeps it. A live one shows so from the next request on.
func (s steward) dress(ctx context.Context, e store.ShowcaseEntry, d preview.Dress) error {
	if !d.Valid() {
		return errDress
	}
	cover, ctype, err := func() ([]byte, string, error) {
		if !s.press.take() {
			return nil, "", errCoverBusy
		}
		defer s.press.leave() // whatever the drawing comes to, the press is free for the next
		return drawBox(e, d)
	}()
	if err != nil {
		return err
	}
	if err := s.st.SetShowcaseLook(ctx, e.Revision, store.ShowcaseLook{ID: lookID(e.Revision, d), Letters: d.Letters, Place: d.Place, Side: d.Side,
		Closer: d.Closer, X: d.X, Y: d.Y, Cover: cover, CoverType: ctype}); err != nil {
		return err
	}
	if e.State == store.EntryLive {
		return s.did(ctx, e.Revision, "dressed")
	}
	return nil
}

// decide records a decision on one version. An approval puts the box on the shelf in the look that it has,
// or in the one that it starts with.
func (s steward) decide(ctx context.Context, revision, state, reason string, pool bool) (store.ShowcaseEntry, error) {
	if state == store.EntryLive {
		e, err := s.st.ShowcaseEntryAt(ctx, revision)
		if err == nil && (e.State == store.EntryWaiting || e.State == store.EntryAsk) {
			// Whatever is wrong with the look, the box can stand as the maker sent it.
			d, err := s.dressOf(ctx, e)
			if err == nil && !d.chosen {
				err = s.dress(ctx, e, d.Dress)
			}
			if err != nil && !errors.Is(err, store.ErrStale) {
				logEntry(revision, "could not be dressed: "+err.Error())
			}
		}
	}
	e, err := s.st.DecideShowcaseEntry(ctx, revision, state, reason, pool, s.now())
	if err != nil {
		return e, err
	}
	return e, s.did(ctx, revision, state)
}

// remove takes an entry down, its live version and one that waits.
func (s steward) remove(ctx context.Context, name string) error {
	if err := s.st.RemoveShowcaseEntry(ctx, name, "", s.now()); err != nil {
		return err
	}
	u, err := s.undoOf(ctx, name)
	if err != nil {
		return err
	}
	return s.did(ctx, u.Revision, store.EntryRemoved)
}

// undoOf is the last decision on an entry while it can be taken back.
func (s steward) undoOf(ctx context.Context, name string) (store.ShowcaseUndo, error) {
	undos, err := s.st.ShowcaseUndos(ctx, s.now())
	if err != nil {
		return store.ShowcaseUndo{}, err
	}
	i := slices.IndexFunc(undos, func(u store.ShowcaseUndo) bool { return u.Name == name })
	if i < 0 {
		return store.ShowcaseUndo{}, store.ErrNoUndo
	}
	return undos[i], nil
}

// defaultFront is how long an entry stands in front when the steward names no other time.
const defaultFront = 14

// front puts a live entry in front for so many days, 0 for until the steward stops it. With premiere the same
// press opens it with one, and an entry that has one keeps it either way.
func (s steward) front(ctx context.Context, name string, days int, big, premiere bool) (store.ShowcaseFront, error) {
	f := store.ShowcaseFront{Since: s.now().UTC(), Big: big}
	if days > 0 {
		f.Until = f.Since.AddDate(0, 0, days)
	}
	live, err := s.st.LiveShowcaseEntry(ctx, name)
	if err == nil {
		err = s.st.FeatureShowcaseEntry(ctx, name, f, premiere)
	}
	if err != nil {
		return f, err
	}
	err = s.did(ctx, live.Revision, "in front")
	if err == nil && premiere && live.Premiere.IsZero() {
		err = s.did(ctx, live.Revision, "premiere")
	}
	return f, err
}

func (s steward) unfront(ctx context.Context, name string) error {
	live, err := s.st.LiveShowcaseEntry(ctx, name)
	if err == nil {
		err = s.st.UnfeatureShowcaseEntry(ctx, name)
	}
	if err != nil {
		return err
	}
	return s.did(ctx, live.Revision, "not in front")
}

var errNoPremiere = errors.New("the entry has no premiere")

// endPremiere takes the premiere of a live entry away, and leaves its place in front. errNoPremiere when it has
// none.
func (s steward) endPremiere(ctx context.Context, name string) error {
	live, err := s.st.LiveShowcaseEntry(ctx, name)
	if err != nil {
		return err
	}
	if err := s.st.EndShowcasePremiere(ctx, name); errors.Is(err, store.ErrNoRows) {
		return errNoPremiere
	} else if err != nil {
		return err
	}
	return s.did(ctx, live.Revision, "premiere ended")
}

func (s steward) undo(ctx context.Context, name string) (store.ShowcaseUndo, error) {
	u, err := s.st.UndoShowcaseDecision(ctx, name, s.now())
	if err != nil {
		return u, err
	}
	return u, s.did(ctx, u.Revision, "undo of "+u.Act)
}

func (s steward) forget(ctx context.Context, name string) error {
	u, err := s.undoOf(ctx, name)
	if err == nil {
		err = s.st.ForgetShowcaseUndo(ctx, name)
	}
	if err != nil {
		return err
	}
	return s.did(ctx, u.Revision, "forgotten")
}

// entryVersion is what stands in the address of a live entry's cover: its revision, and the look that the
// steward gave the box.
func entryVersion(e store.ShowcaseEntry) string {
	if e.Look.ID == "" {
		return e.Revision
	}
	return e.Revision + "." + e.Look.ID
}

// frontsFirst sorts the entries that stand in front now to the front, the last one put there first, and
// keeps the order of the others.
func frontsFirst(es []store.ShowcaseEntry, now time.Time) []store.ShowcaseEntry {
	es = slices.Clone(es) // the store keeps its list for the next request
	slices.SortStableFunc(es, func(a, b store.ShowcaseEntry) int {
		switch x, y := a.Front.At(now), b.Front.At(now); {
		case x && y:
			return b.Front.Since.Compare(a.Front.Since)
		case x:
			return -1
		case y:
			return 1
		}
		return 0
	})
	return es
}
