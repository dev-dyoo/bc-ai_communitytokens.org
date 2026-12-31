package gateway

import (
	"bytes"
	"encoding/base64"
	"html"
	"image"
	"image/color"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// calmCover is a cover of one colour as a maker sends it: small, so that the race detector gets through it,
// and drawn once for each colour.
func calmCover(t *testing.T, c color.Color) string {
	t.Helper()
	held, _ := calmCovers.Load(c)
	if sent, ok := held.(string); ok {
		return sent
	}
	sent := base64.StdEncoding.EncodeToString(coverPNG(t, coverPlain(720, 960, c)))
	calmCovers.Store(c, sent)
	return sent
}

var calmCovers sync.Map

// coverAt is the address of a live entry's cover, as the public list has it.
func (e entryEnv) coverAt(name string) string {
	e.t.Helper()
	for _, x := range e.live() {
		if x.Name == name {
			return x.Cover
		}
	}
	e.t.Fatalf("%s is not live", name)
	return ""
}

var sideRE = regexp.MustCompile(`data-entry="moss-garden"[^>]*data-side="(\d+)"`)

// TestApprovalDressesTheBox: an approval draws the title on the maker's picture and gives the side a
// colour near it. The shelf, the page, the small cover and the preview of a shared link show that box.
func TestApprovalDressesTheBox(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	ada := e.maker("ada")
	sent := e.send(ada, map[string]any{"cover": calmCover(t, color.RGBA{R: 200, G: 40, B: 40, A: 255})})
	if got := e.mustAdmin("showcase-dress", sent.Revision); !regexp.MustCompile(`^moss-garden \(` + sent.Revision + `\): [a-z]+ at the top, side 11, the whole picture; nobody has chosen yet\n`).MatchString(got) {
		t.Errorf("before the approval: %q", got)
	}
	e.mustAdmin("showcase-approve", sent.Revision)
	at := e.coverAt("moss-garden")
	if !regexp.MustCompile(`^/api/showcase/entries/moss-garden/cover\?v=` + sent.Revision + `\.[0-9a-f]{16}$`).MatchString(at) {
		t.Errorf("the cover is at %s", at)
	}
	r := e.do("GET", at, nil).want(t, http.StatusOK)
	own := e.mustAdmin("showcase-picture", sent.Revision)
	if string(r.body) == own || len(r.body) > maxCoverOut {
		t.Errorf("the served cover has %d bytes, and is the maker's: %v", len(r.body), string(r.body) == own)
	}
	if box := e.mustAdmin("showcase-box", sent.Revision); box != string(r.body) {
		t.Error("showcase-box prints another picture than the site serves")
	}
	if size, _, err := image.DecodeConfig(bytes.NewReader(r.body)); err != nil || size.Width != 720 || size.Height != 960 {
		t.Errorf("the cover is %v, %v", size, err)
	}
	e.do("GET", at+"&w=360", nil).want(t, http.StatusOK)
	e.do("GET", "/api/showcase/entries/moss-garden/cover?v="+sent.Revision, nil).want(t, http.StatusNotFound)
	for _, path := range []string{"/showcase", "/showcase/moss-garden", "/"} {
		page := html.UnescapeString(string(e.do("GET", path, nil).want(t, http.StatusOK).body))
		if m := sideRE.FindStringSubmatch(page); !strings.Contains(page, at) || path != "/showcase/moss-garden" && (m == nil || m[1] != "11") {
			t.Errorf("%s shows another box: %q", path, m)
		}
	}
	if es := e.mine(ada); es[0].Cover != at {
		t.Errorf("the maker's own list has the cover at %s", es[0].Cover)
	}

	// Dressed again while live: a new address, for the preview of a shared link too.
	shared := e.shared("/showcase/moss-garden")
	want := "moss-garden (" + sent.Revision + "): steel at the foot, side 48, 130% closer at 20,80\n"
	wantText(t, "a new dress", e.mustAdmin("showcase-dress", "moss-garden", "--letters", "steel", "--place", "foot", "--side", "48", "--closer", "130", "--at", "20,80"), want)
	wantText(t, "the dress read back", e.mustAdmin("showcase-dress", sent.Revision), want)
	if next := e.coverAt("moss-garden"); next == at {
		t.Error("a new dress keeps the cover's address")
	}
	e.do("GET", at, nil).want(t, http.StatusNotFound)
	if e.shared("/showcase/moss-garden") == shared {
		t.Error("a new dress keeps the preview's address")
	}
	wantDrawn(t, e.do("GET", e.shared("/showcase/moss-garden"), nil))
	if m := sideRE.FindStringSubmatch(string(e.do("GET", "/showcase", nil).body)); m == nil || m[1] != "48" {
		t.Errorf("the shelf has side %q", m)
	}
	wantText(t, "one value changed", e.mustAdmin("showcase-dress", "moss-garden", "--letters", "none", "--closer", "100"),
		"moss-garden ("+sent.Revision+"): no letters, side 48, the whole picture\n")
	if r := e.do("GET", e.coverAt("moss-garden"), nil).want(t, http.StatusOK); string(r.body) != own {
		t.Error("without letters and whole, the cover is another than the maker's")
	}
}

// TestDressRefusals: the command says what it takes.
func TestDressRefusals(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	sent := e.send(e.maker("ada"), nil)
	for _, args := range [][]string{{}, {sent.Revision, "--letters"}, {sent.Revision, "--letters", "comic"}, {sent.Revision, "--place", "middle"}, {sent.Revision, "--side", "49"},
		{sent.Revision, "--side", "x"}, {sent.Revision, "--closer", "161"}, {sent.Revision, "--at", "5"}, {sent.Revision, "--at", "5,101"}, {sent.Revision, sent.Revision}, {sent.Revision, "--colour", "red"}} {
		e.wantAdminError("showcase-dress takes REVISION or NAME", append([]string{"showcase-dress"}, args...)...)
	}
	e.wantAdminError("no version rev_none", "showcase-dress", "rev_none")
	e.wantAdminError("no entry moss-garden is live", "showcase-dress", "moss-garden") // it waits
	e.mustAdmin("showcase-decline", sent.Revision, "why")
	e.wantAdminError(sent.Revision+" was declined, so there is no box to dress", "showcase-dress", sent.Revision, "--side", "3")
	e.wantAdminError(sent.Revision+" was declined, so there is no box to dress", "showcase-box", sent.Revision)
}

// TestDressOfANewVersion: a new version begins with the lettering and the place of the live one, and with
// its crop and colour too while the picture is the same.
func TestDressOfANewVersion(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	ada := e.maker("ada")
	red := map[string]any{"cover": calmCover(t, color.RGBA{R: 200, G: 40, B: 40, A: 255})}
	first := e.send(ada, red)
	e.mustAdmin("showcase-dress", first.Revision, "--letters", "gold", "--place", "foot", "--side", "40", "--closer", "120", "--at", "10,20")
	e.mustAdmin("showcase-approve", first.Revision)
	if got := e.mustAdmin("showcase-dress", "moss-garden"); !strings.Contains(got, "gold at the foot, side 40, 120% closer at 10,20\n") {
		t.Errorf("the approval changed the dress that the steward chose: %q", got)
	}
	same := e.change(ada, "moss-garden", map[string]any{"cover": red["cover"], "line": "Other words."})
	if got := e.mustAdmin("showcase-dress", same.Revision); !strings.Contains(got, ": gold at the foot, side 40, 120% closer at 10,20; ") {
		t.Errorf("with the same picture the new version begins with %q", got)
	}
	other := e.change(ada, "moss-garden", map[string]any{"cover": calmCover(t, color.RGBA{R: 40, G: 160, B: 40, A: 255})})
	if got := e.mustAdmin("showcase-dress", other.Revision); !strings.Contains(got, ": gold at the foot, side 29, the whole picture; ") {
		t.Errorf("with another picture the new version begins with %q", got)
	}
}

// TestUndressedBoxStays: an entry that was live before boxes were dressed keeps the maker's picture, its
// cover's address and the colour that comes from its name.
func TestUndressedBoxStays(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	sent := e.send(e.maker("ada"), nil)
	e.decide(sent.Revision, store.EntryLive, "", false) // as the release before this one did
	if at := e.coverAt("moss-garden"); at != "/api/showcase/entries/moss-garden/cover?v="+sent.Revision {
		t.Errorf("the cover is at %s", at)
	}
}

// TestAdminShowcaseFront: an entry goes in front, for a time or until the steward stops it, and the pages
// follow the clock.
func TestAdminShowcaseFront(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	for i, title := range []string{"Old Box", "Mid Box", "New Box", "Last Box"} {
		sent := e.send(e.maker("m"+title[:3]), map[string]any{"title": title})
		e.decide(sent.Revision, store.EntryLive, "", i == 2)
		e.clock.Advance(time.Minute)
	}
	day := func(n int) string { return e.clock.Now().UTC().AddDate(0, 0, n).Format("2 January 2006") }
	wantText(t, "in front", e.mustAdmin("showcase-feature", "old-box", "--no-premiere"), "old-box stands in front until "+day(14)+"\n")
	e.clock.Advance(time.Minute)
	wantText(t, "the big box", e.mustAdmin("showcase-feature", "mid-box", "--days", "7", "--big", "--no-premiere"), "mid-box stands in front until "+day(7)+", as the big box of the landing page\n")
	if got := strings.Join(e.shelf("/showcase"), " "); got != "mid-box old-box new-box last-box" {
		t.Errorf("the showcase has %q", got)
	}
	page := string(e.do("GET", "/", nil).want(t, http.StatusOK).body)
	if m := regexp.MustCompile(`data-entry="([^"]+)"`).FindStringSubmatch(page); m == nil || m[1] != "mid-box" {
		t.Errorf("the landing page begins with %q", m)
	}
	e.clock.Advance(7 * 24 * time.Hour)
	if got := strings.Join(e.shelf("/showcase"), " "); got != "old-box new-box last-box mid-box" {
		t.Errorf("a week later the showcase has %q", got)
	}
	e.mustAdmin("showcase-feature", "last-box", "--until-stopped")
	e.mustAdmin("showcase-feature", "new-box", "--until-stopped")
	e.wantAdminError("3 entries stand in front already: stop one with showcase-unfeature NAME first", "showcase-feature", "mid-box")
	wantText(t, "stopped", e.mustAdmin("showcase-unfeature", "last-box"), "last-box stands in its own place again\n")
	e.wantAdminError("last-box does not stand in front", "showcase-unfeature", "last-box")
	e.wantAdminError("no entry nothing is live", "showcase-feature", "nothing")
	for _, args := range [][]string{{}, {"old-box", "--days"}, {"old-box", "--days", "0"}, {"old-box", "--days", "366"}, {"old-box", "--days", "3", "--until-stopped"}, {"old-box", "new-box"}, {"old-box", "--small"}} {
		e.wantAdminError("showcase-feature takes NAME", append([]string{"showcase-feature"}, args...)...)
	}
}

// TestAdminShowcaseUndo: the terminal takes a decision back, forgets it, and reads the desk's log.
func TestAdminShowcaseUndo(t *testing.T) {
	t.Parallel()
	e := newEntryEnv(t)
	sent := e.send(e.maker("ada"), nil)
	picture := e.mustAdmin("showcase-picture", sent.Revision)
	e.wantAdminError("nothing to undo for moss-garden", "showcase-undo", "moss-garden")
	e.mustAdmin("showcase-decline", sent.Revision, "It does not load.")
	e.clock.Advance(29 * time.Minute)
	wantText(t, "an undo", e.mustAdmin("showcase-undo", "moss-garden"), "took back that "+sent.Revision+" was declined; it waits again\n")
	if got := e.mustAdmin("showcase-picture", sent.Revision); got != picture {
		t.Error("the picture did not come back")
	}
	e.mustAdmin("showcase-approve", sent.Revision)
	wantText(t, "an undo of an approval", e.mustAdmin("showcase-undo", "moss-garden"), "took back that "+sent.Revision+" went live; it waits again\n")
	wantEntries(t, "the shelf after it", e.live(), "")
	e.mustAdmin("showcase-approve", sent.Revision)
	e.mustAdmin("showcase-remove", "moss-garden")
	wantText(t, "an undo of a removal", e.mustAdmin("showcase-undo", "moss-garden"), "took back that "+sent.Revision+" was taken down; it is live again\n")
	e.mustAdmin("showcase-remove", "moss-garden")
	wantText(t, "a removal forgotten", e.mustAdmin("showcase-forget", "moss-garden"), "what the last decision on moss-garden dropped is deleted\n")
	e.wantAdminError("nothing to undo for moss-garden", "showcase-undo", "moss-garden")
	e.wantAdminError("nothing to forget for moss-garden", "showcase-forget", "moss-garden")
	log := e.mustAdmin("desk-log")
	for _, want := range []string{"  " + sent.Revision + "  declined  terminal\n", "  undo ", "  live ", "  removed "} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
	if n := strings.Count(log, "\n"); n != 9 {
		t.Errorf("the log has %d lines, want 9:\n%s", n, log)
	}
	e.wantAdminError("desk-log takes DAYS", "desk-log", "0")
}
