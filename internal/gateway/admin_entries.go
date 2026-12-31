package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// maxEntryReason is the most characters of a reason that the maker reads.
const maxEntryReason = 500

// adminEntries runs the commands for what makers send for the showcase. Each
// writes its decision to the database, which the serving gateway reads on every request.
func adminEntries(ctx context.Context, st *store.Store, cmd string, rest []string, out io.Writer, now func() time.Time) error {
	done := func(format string, a ...any) error {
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
	// withReason reads who or what the command is about, and the reason its maker reads.
	withReason := func(what string) (ref, reason string, err error) {
		if len(rest) > 1 {
			ref, reason = strings.TrimSpace(rest[0]), cleanEntryLine(strings.Join(rest[1:], " "))
		}
		if ref == "" || reason == "" {
			return "", "", fmt.Errorf("%s needs %s and a \"REASON\" that its maker reads\n%s", cmd, what, AdminUsage)
		}
		if n := utf8.RuneCountInString(reason); n > maxEntryReason {
			return "", "", fmt.Errorf("a reason is at most %d characters, and this one has %d", maxEntryReason, n)
		}
		return ref, reason, nil
	}
	switch cmd {
	case "showcase-queue":
		if len(rest) != 0 {
			return fmt.Errorf("%s takes no argument\n%s", cmd, AdminUsage)
		}
		queue, err := entryQueue(ctx, st)
		if err != nil {
			return err
		}
		return done("%s", queue)
	case "showcase-picture":
		revision, err := one("the REVISION")
		if err != nil {
			return err
		}
		return entryPicture(ctx, st, revision, out)
	case "showcase-approve":
		revision, pool := "", false
		for _, a := range rest {
			switch a = strings.TrimSpace(a); {
			case a == "--pool" && !pool:
				pool = true
			case a != "" && !strings.HasPrefix(a, "-") && revision == "":
				revision = a
			default:
				return fmt.Errorf("%s takes REVISION, and --pool for the strip\n%s", cmd, AdminUsage)
			}
		}
		if revision == "" {
			return fmt.Errorf("%s takes REVISION, and --pool for the strip\n%s", cmd, AdminUsage)
		}
		result, err := approveEntry(ctx, terminal(st, now), revision, pool)
		if err != nil {
			return err
		}
		return done("%s", result)
	case "showcase-ask", "showcase-decline":
		revision, reason, err := withReason("REVISION")
		if err != nil {
			return err
		}
		state, did := store.EntryAsk, "asked for a change to"
		if cmd == "showcase-decline" {
			state, did = store.EntryDeclined, "declined"
		}
		e, err := decideEntry(ctx, terminal(st, now), revision, state, reason, false)
		if err != nil {
			return err
		}
		reads := "its maker reads: " + reason
		if k, err := st.GetKey(ctx, e.KeyID); err == nil && k.Disabled {
			reads = "its key is disabled, so its maker cannot read the reason"
		}
		return done("%s %s (%s); %s\n", did, e.Name, e.Revision, reads)
	case "showcase-decline-key":
		ref, reason, err := withReason("LABEL")
		if err != nil {
			return err
		}
		result, err := declineKeyEntries(ctx, st, ref, reason, now)
		if err != nil {
			return err
		}
		return done("%s", result)
	case "showcase-remove":
		name, err := one("the entry's NAME")
		if err != nil {
			return err
		}
		if err := terminal(st, now).remove(ctx, name); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no entry %s is live or waits", name)
		} else if err != nil {
			return err
		}
		return done("%s is off the showcase; its name stays with its maker's key\n", name)
	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, AdminUsage)
	}
}

// decideEntry records the steward's decision on one version. The store's ErrStale becomes words that
// name the version to look at, if one waits.
func decideEntry(ctx context.Context, s steward, revision, state, reason string, pool bool) (store.ShowcaseEntry, error) {
	st := s.st
	e, err := s.decide(ctx, revision, state, reason, pool)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return e, noEntryVersion(revision)
	case errors.Is(err, store.ErrEntryShelfFull):
		return e, fmt.Errorf("%w (%d): take one down with showcase-remove NAME first", err, store.MaxLiveShowcaseEntries)
	case !errors.Is(err, store.ErrStale):
		return e, err
	}
	old, oldErr := st.ShowcaseEntryAt(ctx, revision)
	switch {
	case oldErr != nil:
		return e, oldErr
	case e.Revision != "":
		return e, fmt.Errorf("%s %s: %s waits, so look at that one first", revision, entryStateWords(old.State), e.Revision)
	case old.State == store.EntryLive:
		return e, fmt.Errorf("%s is live: showcase-remove %s takes it down", revision, old.Name)
	}
	return e, fmt.Errorf("%s %s, and no version of %s waits", revision, entryStateWords(old.State), old.Name)
}

func noEntryVersion(revision string) error {
	return fmt.Errorf("no version %s: showcase-queue shows the REVISION of each that waits", revision)
}

// entryStateWords says what became of a version that takes no decision, as in "rev_1 was replaced".
func entryStateWords(state string) string {
	if state == store.EntryLive {
		return "is live"
	}
	return "was " + state
}

// approveEntry puts a version on the shelf and says whether it has the strip, and why it lacks it.
func approveEntry(ctx context.Context, s steward, revision string, pool bool) (string, error) {
	st := s.st
	sent, err := st.ShowcaseEntryAt(ctx, revision)
	if errors.Is(err, store.ErrNoRows) {
		return "", noEntryVersion(revision)
	} else if err != nil {
		return "", err
	}
	before, err := st.LiveShowcaseEntry(ctx, sent.Name) // zero when the entry is new
	if err != nil && !errors.Is(err, store.ErrNoRows) {
		return "", err
	}
	e, err := decideEntry(ctx, s, revision, store.EntryLive, "", pool)
	if err != nil {
		return "", err
	}
	line := e.Name + " is live as " + e.Revision
	if e.Pool {
		return line + ", with the strip\n", nil
	}
	line += ", without the strip\n"
	again := "run showcase-approve " + e.Revision + " --pool\n"
	switch {
	case before.Pool && before.Address != e.Address:
		line += "the address is new, so the strip is gone: once you have seen the calls there, " + again
	case e.ClaimsPool:
		line += "the maker asks for the strip: once you have seen the calls, " + again
	}
	return line, nil
}

// declineKeyEntries declines every version of a key that waits or was asked to change, and names the
// entries of that key that are live.
func declineKeyEntries(ctx context.Context, st *store.Store, ref, reason string, now func() time.Time) (string, error) {
	k, err := st.ResolveKeyRef(ctx, ref)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return "", fmt.Errorf("no key with id or label %s", ref)
	case errors.Is(err, store.ErrAmbiguousKey):
		return "", fmt.Errorf("more than one key has the label %s: give the key's id, which showcase-queue shows", ref)
	case err != nil:
		return "", err
	}
	es, err := st.ShowcaseEntriesOf(ctx, k.ID)
	if err != nil {
		return "", err
	}
	var out, live strings.Builder
	n := 0
	for _, e := range es {
		switch e.State {
		case store.EntryLive:
			fmt.Fprintf(&live, "%s is still live: showcase-remove %s takes it down\n", e.Name, e.Name)
		case store.EntryWaiting, store.EntryAsk:
			_, err := terminal(st, now).decide(ctx, e.Revision, store.EntryDeclined, reason, false)
			if errors.Is(err, store.ErrStale) { // its maker replaced it or took it down meanwhile
				fmt.Fprintf(&out, "%s (%s) changed meanwhile: look at showcase-queue again\n", e.Name, e.Revision)
				continue
			}
			if err != nil {
				return "", fmt.Errorf("%d declined, then %s: %w", n, e.Revision, err)
			}
			n++
			fmt.Fprintf(&out, "declined %s (%s)\n", e.Name, e.Revision)
		}
	}
	versions, whose := "versions", "their"
	if n == 1 {
		versions, whose = "version", "its"
	}
	switch {
	case n == 0:
		fmt.Fprintf(&out, "no version from key %s waits\n", k.Label)
	case k.Disabled:
		fmt.Fprintf(&out, "%d %s from key %s declined; the key is disabled, so %s maker cannot read the reason\n", n, versions, k.Label, whose)
	default:
		fmt.Fprintf(&out, "%d %s from key %s declined; %s maker reads: %s\n", n, versions, k.Label, whose, reason)
	}
	return out.String() + live.String(), nil
}

// onTerminal reports whether out is a terminal, which would take a picture's bytes as commands.
func onTerminal(out io.Writer) bool {
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// entryPicture writes the cover of one version to out, and refuses a terminal, which would take the
// bytes as commands. deploy/admin.sh makes the same check on the steward's own computer, since over
// SSH out is a pipe.
func entryPicture(ctx context.Context, st *store.Store, revision string, out io.Writer) error {
	if onTerminal(out) {
		return fmt.Errorf("a picture goes to a file: showcase-picture %s > cover.png", revision)
	}
	e, err := st.ShowcaseEntryAt(ctx, revision)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return noEntryVersion(revision)
	case err != nil:
		return err
	case len(e.Cover) == 0:
		return fmt.Errorf("%s %s, and its picture is gone", revision, entryStateWords(e.State))
	}
	if _, err := out.Write(e.Cover); err != nil {
		return fmt.Errorf("writing the picture failed: %w", err)
	}
	return nil
}

// entryQueue is the text of showcase-queue: each version that waits, the oldest first.
func entryQueue(ctx context.Context, st *store.Store) (string, error) {
	queue, err := st.ShowcaseQueue(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	switch len(queue) {
	case 0:
		return "no entry waits\n", nil
	case 1:
		b.WriteString("1 entry waits\n")
	default:
		fmt.Fprintf(&b, "%d entries wait, the oldest first\n", len(queue))
	}
	for _, e := range queue {
		live, err := st.LiveShowcaseEntry(ctx, e.Name)
		if err != nil && !errors.Is(err, store.ErrNoRows) {
			return "", err
		}
		k, err := st.GetKey(ctx, e.KeyID)
		if err != nil && !errors.Is(err, store.ErrNoRows) {
			return "", err
		}
		b.WriteByte('\n')
		writeQueued(&b, e, live, k)
	}
	return b.String(), nil
}

// queueTextWidth is the columns that a line of the queue has for text after its label, on a terminal
// 80 columns wide.
const queueTextWidth = 80 - 11

// wrapColumns cuts text into lines of at most width columns, at a space where a line has one.
func wrapColumns(text string, width int) []string {
	var lines []string
	for {
		end, space, used := len(text), 0, 0
		for i, r := range text {
			if r == ' ' {
				space = i
			}
			if used += columnsOf(r); used > width {
				end = i
				break
			}
		}
		if end == len(text) {
			return append(lines, text)
		}
		next := end
		if space > 0 {
			end, next = space, space+1
		}
		lines, text = append(lines, text[:end]), text[next:]
	}
}

// columnsOf returns the most columns that a terminal gives to r: none for a mark or a joiner, two
// for whatever may be a wide letter or a picture, and one for the rest.
func columnsOf(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case r >= 0x1100:
		return 2
	}
	return 1
}

// entryCheck is something about a version that asks the steward for a second look. About is what it
// concerns: the kind, the title, the address, the maker's name in by, the trailer, the shop, or the strip.
type entryCheck struct{ About, Text string }

// entryChecks looks over a waiting version, for the terminal's queue, the mail and the desk alike. live is
// the entry's live version, zero when there is none.
func entryChecks(e, live store.ShowcaseEntry) []entryCheck {
	var out []entryCheck
	letters := func(about, what, text string) {
		switch {
		case mixedAlphabets(text):
			out = append(out, entryCheck{about, fmt.Sprintf("%s mixes alphabets: %+q", what, text)})
		case strangeLetters(text):
			out = append(out, entryCheck{about, fmt.Sprintf("%s has letters that the checks do not know: %+q", what, text)})
		}
	}
	if _, known := web.KindNamed(e.Kind); !known {
		out = append(out, entryCheck{"kind", fmt.Sprintf("this gateway does not know the category %q", cleanEntryLine(e.Kind))})
	}
	letters("title", "the title", cleanEntryLine(e.Title))
	moved := live.Revision != "" && live.Address != e.Address
	if moved {
		out = append(out, entryCheck{"address", "the address is new: it was " + asciiAddress(live.Address)})
	}
	for _, l := range []struct{ about, now, was string }{{"trailer", e.Trailer, live.Trailer}, {"shop", e.Shop, live.Shop}} {
		if live.Revision == "" || l.now == "" || l.now == l.was {
			continue
		}
		was := "there was none"
		if l.was != "" {
			was = "it was " + asciiAddress(l.was)
		}
		out = append(out, entryCheck{l.about, "the link to a " + l.about + " is new: " + was})
	}
	letters("by", "the maker's name", cleanEntryLine(e.By))
	if live.Pool && moved {
		out = append(out, entryCheck{"strip", "approval drops the strip unless you give it again"})
	}
	return out
}

// writeQueued writes one waiting version for the steward's terminal. live is the entry's live
// version and k the maker's key, each zero when there is none. The maker's words are cleaned again
// here, whatever the row holds, and each line of them stands behind a label or its room, so they
// cannot pass for the queue's own. An address stays in one piece, to be copied, and has no space.
func writeQueued(b *strings.Builder, e, live store.ShowcaseEntry, k store.Key) {
	whole := func(label, text string) { fmt.Fprintf(b, "  %-9s%s\n", label, text) }
	field := func(label, text string) {
		for _, line := range wrapColumns(text, queueTextWidth) {
			whole(label, line)
			label = ""
		}
	}
	checks := entryChecks(e, live)
	check := func(about string) {
		for _, c := range checks {
			switch {
			case c.About != about:
			case about == "address", about == "trailer", about == "shop": // it holds one, which stays in one piece
				whole("check", c.Text)
			case about == "strip":
				field("check", c.Text+" with --pool")
			default:
				field("check", c.Text)
			}
		}
	}
	kind := web.KindOf(e.Kind)
	changes := live.Revision != ""
	if changes {
		fmt.Fprintf(b, "%s  a change to a live %s\n", e.Revision, kind.Noun)
	} else {
		fmt.Fprintf(b, "%s  a new %s\n", e.Revision, kind.Noun)
	}
	check("kind")
	title, by := cleanEntryLine(e.Title), cleanEntryLine(e.By)
	field("title", title)
	check("title")
	field("line", cleanEntryLine(e.Line))
	whole("address", asciiAddress(e.Address))
	moved := changes && live.Address != e.Address
	check("address")
	for _, l := range []struct{ label, address string }{{"trailer", e.Trailer}, {"shop", e.Shop}} {
		if l.address != "" {
			whole(l.label, asciiAddress(l.address))
		}
		check(l.label)
	}
	field("by", by)
	check("by")
	if with := cleanEntryLine(e.CreatedWith); with != "" {
		field("with", with)
	}
	if made := cleanEntryText(e.Made); made != "" {
		for i, line := range strings.Split(made, "\n") {
			switch {
			case i == 0:
				field("made", line)
			case line == "":
				b.WriteByte('\n')
			default:
				field("", line)
			}
		}
	}
	field("name", cleanEntryLine(e.Name))
	field("costs", map[bool]string{true: "money", false: "nothing"}[e.Paid])
	switch {
	case live.Pool && !moved:
		field("strip", "given, and it stays with this address")
	case e.ClaimsPool:
		field("strip", fmt.Sprintf("claimed: the maker ticked %q", kind.Pool))
	default:
		field("strip", "not claimed")
	}
	check("strip")
	field("picture", strings.ToUpper(strings.TrimPrefix(e.CoverType, "image/")))
	key := "key " + k.Label + " (" + e.KeyID + ")"
	if k.Disabled {
		key += ", which is disabled"
	}
	field("sent", e.SentAt.UTC().Format("2006-01-02 15:04")+" UTC, by "+key)
}

// asciiAddress is an address as it was sent, with every character outside printable ASCII spelled
// out. The checks refuse such an address, and this holds for whatever a row holds.
func asciiAddress(address string) string {
	quoted := strconv.QuoteToASCII(address)
	return quoted[1 : len(quoted)-1]
}
