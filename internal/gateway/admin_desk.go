package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
)

// terminal is the steward at the admin commands.
func terminal(st *store.Store, now func() time.Time) steward {
	return steward{st: st, now: now, press: coverDesk}
}

const (
	dressForms = "takes REVISION or NAME, and any of --letters moonlight|sunset|steel|gold|leaf|none, --place top|foot, --side 1 to 48, --closer 100 to 160, --at X,Y with each from 0 to 100"
	frontForms = "takes NAME, and --days 1 to 365 or --until-stopped, --big for the first place of the landing page, and --no-premiere to open it without one"
)

// adminDesk runs the commands that dress a maker's box, put it in front, take a decision back and read who
// decided what (ADR 0090). The desk on the web calls the same functions.
func adminDesk(ctx context.Context, st *store.Store, cmd string, rest []string, out io.Writer, now func() time.Time) error {
	s := terminal(st, now)
	say := func(format string, a ...any) error {
		if _, err := fmt.Fprintf(out, format, a...); err != nil {
			return fmt.Errorf("%s is done, but writing its result failed: %w", cmd, err)
		}
		return nil
	}
	one := func(what string) (string, error) {
		if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
			return "", fmt.Errorf("%s needs one argument, %s\n%s", cmd, what, AdminUsage)
		}
		return strings.TrimSpace(rest[0]), nil
	}
	switch cmd {
	case "showcase-dress":
		line, err := adminDress(ctx, s, rest)
		if err != nil {
			return err
		}
		return say("%s", line)
	case "showcase-box":
		revision, err := one("the REVISION")
		if err != nil {
			return err
		}
		return adminBox(ctx, s, revision, out)
	case "showcase-feature":
		origin, err := st.Setting(ctx, settingSiteOrigin)
		if err != nil {
			return err
		}
		line, err := adminFront(ctx, s, rest, origin)
		if err != nil {
			return err
		}
		return say("%s", line)
	case "showcase-unfeature":
		name, err := one("the entry's NAME")
		if err != nil {
			return err
		}
		if err := s.unfront(ctx, name); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("%s does not stand in front", name)
		} else if err != nil {
			return err
		}
		return say("%s stands in its own place again\n", name)
	case "showcase-premiere-end":
		name, err := one("the entry's NAME")
		if err != nil {
			return err
		}
		switch err := s.endPremiere(ctx, name); {
		case errors.Is(err, store.ErrNoRows):
			return fmt.Errorf("no entry %s is live", name)
		case errors.Is(err, errNoPremiere):
			return fmt.Errorf("%s has no premiere", name)
		case err != nil:
			return err
		}
		return say("the premiere of %s is over; its link leads to the entry's page\n", name)
	case "showcase-undo":
		name, err := one("the entry's NAME")
		if err != nil {
			return err
		}
		u, err := s.undo(ctx, name)
		if err != nil {
			return undoError(err, "undo", name)
		}
		return say("took back that %s %s; %s\n", u.Revision, undoWords(u.Act), undoneWords(u.Act))
	case "showcase-forget":
		name, err := one("the entry's NAME")
		if err != nil {
			return err
		}
		if err := s.forget(ctx, name); err != nil {
			return undoError(err, "forget", name)
		}
		return say("what the last decision on %s dropped is deleted\n", name)
	case "desk-code":
		label := cleanEntryLine(strings.Join(rest, " "))
		if n := utf8.RuneCountInString(label); n == 0 || n > maxNote {
			return fmt.Errorf("desk-code needs a LABEL of 1 to %d characters, such as \"Sev's phone\"\n%s", maxNote, AdminUsage)
		}
		origin, err := st.Setting(ctx, settingSiteOrigin)
		if err != nil {
			return err
		}
		code := newCode(deskCodeLen)
		if err := st.AddDeskCode(ctx, hashSecret(code), label, now().Add(deskCodeTime)); err != nil {
			return err
		}
		return say("%s-%s\ntype it at %s/register within %d minutes; it makes one passkey\n", code[:deskCodeLen/2], code[deskCodeLen/2:], strings.Replace(origin, "://", "://steward.", 1), int(deskCodeTime.Minutes()))
	case "desk-passkeys":
		keys, err := st.DeskPasskeys(ctx)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return say("no passkey opens the desk: make a code with desk-code LABEL\n")
		}
		for _, k := range keys {
			used := "never used"
			if !k.UsedAt.IsZero() {
				used = "last used " + k.UsedAt.Format("2006-01-02 15:04")
			}
			if err := say("%d  %s  registered %s  %s\n", k.ID, k.Label, k.CreatedAt.Format("2006-01-02 15:04"), used); err != nil {
				return err
			}
		}
		return nil
	case "desk-passkey-remove":
		if len(rest) != 1 {
			return fmt.Errorf("%s takes the number that desk-passkeys shows\n%s", cmd, AdminUsage)
		}
		id, err := strconv.ParseInt(rest[0], 10, 64)
		if err != nil {
			return fmt.Errorf("%s takes the number that desk-passkeys shows\n%s", cmd, AdminUsage)
		}
		if err := st.RemoveDeskPasskey(ctx, id); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no passkey %d", id)
		} else if err != nil {
			return err
		}
		return say("passkey %d opens the desk no more, and its sessions are over\n", id)
	case "desk-close":
		if len(rest) != 0 {
			return fmt.Errorf("%s takes no argument\n%s", cmd, AdminUsage)
		}
		n, err := st.CloseDeskSessions(ctx)
		if err != nil {
			return err
		}
		return say("the desk is closed: %d %s ended; the passkeys stay\n", n, map[bool]string{true: "session", false: "sessions"}[n == 1])
	case "desk-log":
		days := 30
		if len(rest) > 0 {
			n, err := strconv.Atoi(rest[0])
			if err != nil || n < 1 || n > 400 || len(rest) > 1 {
				return fmt.Errorf("%s takes DAYS, 1 to 400 (default 30)\n%s", cmd, AdminUsage)
			}
			days = n
		}
		acts, err := st.DeskLog(ctx, now().AddDate(0, 0, -days))
		if err != nil {
			return err
		}
		if len(acts) == 0 {
			return say("no decision in the last %d days\n", days)
		}
		for _, a := range acts {
			who := "terminal"
			if a.Passkey != 0 {
				who = fmt.Sprintf("passkey %d", a.Passkey)
			}
			if err := say("%s  %s  %s  %s\n", a.At.UTC().Format("2006-01-02 15:04"), a.Revision, a.Act, who); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, AdminUsage)
}

func undoError(err error, what, name string) error {
	if errors.Is(err, store.ErrNoUndo) {
		return fmt.Errorf("nothing to %s for %s: a decision can be taken back for %d minutes, until its maker sends another version", what, name, int(store.UndoTime.Minutes()))
	}
	return err
}

// undoWords says what a decision did, as in "rev_1 went live".
func undoWords(act string) string {
	switch act {
	case store.EntryLive:
		return "went live"
	case "strip":
		return "got the strip"
	case store.EntryAsk:
		return "was sent back for a change"
	case store.EntryRemoved:
		return "was taken down"
	}
	return "was " + act
}

// undoneWords says what stands now that it is taken back.
func undoneWords(act string) string {
	switch act {
	case store.EntryRemoved:
		return "it is live again"
	case "strip":
		return "it is live without the strip"
	}
	return "it waits again"
}

// boxOf finds the version that REVISION or NAME stands for: that version, or an entry's live one.
func boxOf(ctx context.Context, s steward, ref string) (store.ShowcaseEntry, error) {
	if !strings.HasPrefix(ref, "rev_") {
		e, err := s.st.LiveShowcaseEntry(ctx, ref)
		if errors.Is(err, store.ErrNoRows) {
			return e, fmt.Errorf("no entry %s is live: name a version that waits by its REVISION", ref)
		}
		return e, err
	}
	e, err := s.st.ShowcaseEntryAt(ctx, ref)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return e, noEntryVersion(ref)
	case err != nil:
		return e, err
	case e.State != store.EntryWaiting && e.State != store.EntryAsk && e.State != store.EntryLive:
		return e, fmt.Errorf("%s %s, so there is no box to dress", ref, entryStateWords(e.State))
	}
	return e, nil
}

// adminDress reads showcase-dress's arguments, dresses the box when they change it, and says how it looks.
func adminDress(ctx context.Context, s steward, rest []string) (string, error) {
	bad := fmt.Errorf("showcase-dress %s\n%s", dressForms, AdminUsage)
	ref, set := "", map[string]string{}
	for i := 0; i < len(rest); i++ {
		word := strings.TrimSpace(rest[i])
		flag, dashed := strings.CutPrefix(word, "--")
		switch {
		case !dashed && word != "" && ref == "":
			ref = word
		case dashed && set[flag] == "" && i+1 < len(rest) && strings.Contains(" letters place side closer at ", " "+flag+" "):
			i++
			set[flag] = strings.TrimSpace(rest[i])
		default:
			return "", bad
		}
	}
	if ref == "" {
		return "", bad
	}
	e, err := boxOf(ctx, s, ref)
	if err != nil {
		return "", err
	}
	d, err := s.dressOf(ctx, e)
	if err != nil {
		return "", err
	}
	if len(set) > 0 {
		if d.Dress, err = changeDress(d.Dress, set); err != nil {
			return "", bad
		}
		if err := s.dress(ctx, e, d.Dress); err != nil {
			return "", err
		}
		d.chosen = true
	}
	line := fmt.Sprintf("%s (%s): %s", e.Name, e.Revision, dressWords(d.Dress))
	if !d.chosen {
		line += "; nobody has chosen yet"
	}
	if !preview.Lettered(e.Title) {
		line += "\nthe site's letters cannot write this title, so the front stays without it"
	}
	return line + "\n", nil
}

// changeDress is d with the values in set, named as the command and the desk's form name them.
func changeDress(d preview.Dress, set map[string]string) (preview.Dress, error) {
	number := func(to *int, text string) error {
		n, err := strconv.Atoi(text)
		*to = n
		return err
	}
	for name, v := range set {
		var err error
		switch name {
		case "letters":
			d.Letters = v
		case "place":
			d.Place = v
		case "side":
			err = number(&d.Side, v)
		case "closer":
			err = number(&d.Closer, v)
		case "at":
			x, y, _ := strings.Cut(v, ",")
			err = errors.Join(number(&d.X, x), number(&d.Y, y))
		}
		if err != nil {
			return d, errDress
		}
	}
	if !d.Valid() {
		return d, errDress
	}
	return d, nil
}

func dressWords(d preview.Dress) string {
	words := d.Letters + " at the " + d.Place
	if d.Letters == preview.None {
		words = "no letters"
	}
	words += fmt.Sprintf(", side %d, ", d.Side)
	if d.Closer == 100 {
		return words + "the whole picture"
	}
	return words + fmt.Sprintf("%d%% closer at %d,%d", d.Closer, d.X, d.Y)
}

// adminBox writes the front of a version's box as the site would serve it.
func adminBox(ctx context.Context, s steward, revision string, out io.Writer) error {
	if onTerminal(out) {
		return fmt.Errorf("a picture goes to a file: showcase-box %s > box.png", revision)
	}
	e, err := boxOf(ctx, s, revision)
	if err != nil {
		return err
	}
	l, err := s.st.ShowcaseLookOf(ctx, e.Revision)
	if errors.Is(err, store.ErrNoRows) {
		var d dressed
		if d, err = s.dressOf(ctx, e); err == nil {
			l.Cover, _, err = drawBox(e, d.Dress)
		}
	}
	if err != nil {
		return err
	}
	if _, err := out.Write(l.Cover); err != nil {
		return fmt.Errorf("writing the picture failed: %w", err)
	}
	return nil
}

// adminFront puts an entry in front as showcase-feature's arguments say, and names its premiere under origin,
// the site's address.
func adminFront(ctx context.Context, s steward, rest []string, origin string) (string, error) {
	bad := fmt.Errorf("showcase-feature %s\n%s", frontForms, AdminUsage)
	name, days, timed, big, premiere := "", defaultFront, false, false, true
	for i := 0; i < len(rest); i++ {
		switch word := strings.TrimSpace(rest[i]); {
		case word == "--big" && !big:
			big = true
		case word == "--no-premiere" && premiere:
			premiere = false
		case word == "--until-stopped" && !timed:
			days, timed = 0, true
		case word == "--days" && !timed && i+1 < len(rest):
			i++
			n, err := strconv.Atoi(rest[i])
			if err != nil || n < 1 || n > 365 {
				return "", bad
			}
			days, timed = n, true
		case word != "" && !strings.HasPrefix(word, "-") && name == "":
			name = word
		default:
			return "", bad
		}
	}
	if name == "" {
		return "", bad
	}
	f, err := s.front(ctx, name, days, big, premiere)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return "", fmt.Errorf("no entry %s is live", name)
	case errors.Is(err, store.ErrFrontFull):
		return "", fmt.Errorf("%d entries stand in front already: stop one with showcase-unfeature NAME first", store.MaxFront)
	case err != nil:
		return "", err
	}
	line := name + " stands in front until you stop it"
	if !f.Until.IsZero() {
		line = name + " stands in front until " + f.Until.Format("2 January 2006")
	}
	if big {
		line += ", as the big box of the landing page"
	}
	line += "\n"
	if e, err := s.st.LiveShowcaseEntry(ctx, name); err != nil {
		return "", fmt.Errorf("it is done, and its premiere could not be looked up: %w", err)
	} else if !e.Premiere.IsZero() {
		line += "its premiere is at " + origin + premierePath(name) + "\n"
	}
	return line, nil
}
