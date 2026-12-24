package gateway

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/store"
)

// set puts the fake clock at t.
func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// geneses are the moments the tests use: a box enrolled before the Genesis deadline (the end of 31
// December 2026 in Vancouver, UTC-7, so 07:00 UTC on 1 January) and one after it.
var (
	beforeDeadline = time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	afterDeadline  = time.Date(2027, 1, 1, 8, 0, 1, 0, time.UTC)
)

// board is what GET /api/leaderboard returns, as the test reads it.
func (e *gwEnv) board() leaderboardView {
	e.t.Helper()
	var v leaderboardView
	e.do("GET", "/api/leaderboard", nil).want(e.t, 200).decode(e.t, &v)
	return v
}

// seedBox writes a box with its creation time, and the badges it holds, awarded at that time.
func (e *gwEnv) seedBox(name, display string, created time.Time, held ...string) {
	e.t.Helper()
	ctx := e.t.Context()
	if err := e.st.InsertBox(ctx, store.Box{Name: name, DisplayName: display, OwnerKeyID: "owner-" + name, CreatedAt: created}); err != nil {
		e.t.Fatal(err)
	}
	for i, b := range held {
		src := store.SourceRule
		if b == "eow-founder" || b == "eow-member" || b == "community-builder" {
			src = store.SourceAdmin
		}
		if _, err := e.st.Award(ctx, store.Award{Box: name, Badge: b, AwardedAt: created.Add(time.Duration(i) * time.Minute), Source: src}); err != nil {
			e.t.Fatal(err)
		}
	}
}

// calls writes n served calls to box from key, each with the tokens given.
func (e *gwEnv) calls(box, key string, n, status, prompt, completion int, test bool) {
	e.t.Helper()
	for range n {
		u := store.Usage{ID: newID(), TS: beforeDeadline.Add(time.Hour), Box: box, KeyID: key, Model: "m", Status: status,
			PromptTokens: &prompt, CompletionTokens: &completion, DurationMS: 100, Test: test}
		if err := e.st.InsertUsage(e.t.Context(), u); err != nil {
			e.t.Fatal(err)
		}
	}
}

func classes(rows []foundingRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Box+":"+r.Class)
	}
	return out
}

// TestLeaderboardFounding: the founding rows are the boxes that hold Genesis Member, in the order
// they enrolled, numbered from 1; test boxes, disabled boxes and boxes without the badge are left
// out. A row's class is its box's highest badge in the design's order, and a title the admin set
// takes its place until it is cleared. Each row lists the badges the box holds with their icons.
func TestLeaderboardFounding(t *testing.T) {
	fc := newFakeClock()
	fc.set(beforeDeadline.Add(time.Hour))
	e := newGatewayEnv(t, fc, quietHub)
	t0 := beforeDeadline
	e.seedBox("alpha", "Alpha", t0, "genesis-member", "gpu-contributor", "compute-provider")
	e.seedBox("bravo", "", t0.Add(time.Minute), "genesis-member", "network-node", "public-ai-supporter", "community-builder")
	e.seedBox("charlie", "Charlie", t0.Add(2*time.Minute), "genesis-member")
	e.seedBox("late", "Late", afterDeadline, "gpu-contributor")
	e.seedBox("test-box", "Test", t0.Add(3*time.Minute), "genesis-member")
	e.seedBox("off", "Off", t0.Add(4*time.Minute), "genesis-member")
	if err := e.st.DisableBox(t.Context(), "off"); err != nil {
		t.Fatal(err)
	}

	v := e.board()
	if got, want := classes(v.Founding), []string{"alpha:Compute Provider", "bravo:Public AI Supporter", "charlie:Genesis Member"}; !slices.Equal(got, want) {
		t.Fatalf("founding rows %q, want %q", got, want)
	}
	for i, r := range v.Founding {
		if r.Rank != i+1 {
			t.Errorf("row %d has rank %d", i, r.Rank)
		}
	}
	if v.FoundingCount != 3 || v.Slots != 7 || !v.RecruitmentOpen {
		t.Errorf("count %d, slots %d, open %v; want 3, 7, true", v.FoundingCount, v.Slots, v.RecruitmentOpen)
	}
	if v.Founding[0].DisplayName != "Alpha" || v.Founding[1].DisplayName != "" || !v.Founding[0].EnrolledAt.Equal(t0) {
		t.Errorf("rows carry %+v", v.Founding[:2])
	}
	var held []string
	for _, b := range v.Founding[1].Badges {
		held = append(held, b.ID+"="+b.Icon)
		if b.ShowOrder != badges.ShowOrder(b.ID) {
			t.Errorf("bravo's %s has place %d, want %d", b.ID, b.ShowOrder, badges.ShowOrder(b.ID))
		}
	}
	want := []string{"genesis-member=/img/icons/laurel-24.png", "network-node=/img/icons/server-stack-24.png",
		"public-ai-supporter=/img/icons/globe-24.png", "community-builder=/img/icons/tools-24.png"}
	if !slices.Equal(held, want) {
		t.Errorf("bravo's badges %q, want %q", held, want)
	}
	if v.Founding[1].Badges[0].Label != "Genesis Member" {
		t.Errorf("a badge's label %q", v.Founding[1].Badges[0].Label)
	}

	// The class order: Public AI Supporter, Network Node, Compute Provider, GPU Contributor, Genesis Member.
	e.seedBox("delta", "Delta", t0.Add(5*time.Minute), "genesis-member", "gpu-contributor", "network-node")
	e.seedBox("echo", "Echo", t0.Add(6*time.Minute), "genesis-member", "gpu-contributor")
	e.seedBox("foxtrot", "Foxtrot", t0.Add(7*time.Minute), "genesis-member", "eow-founder")
	fc.Advance(3 * time.Second) // past the cache
	v = e.board()
	if got, want := classes(v.Founding)[3:], []string{"delta:Network Node", "echo:GPU Contributor", "foxtrot:Genesis Member"}; !slices.Equal(got, want) {
		t.Errorf("classes %q, want %q", got, want)
	}

	// A title wins over the badges; clearing it returns the badge's class.
	e.mustAdmin("title", "charlie", "Infra Architect")
	e.mustAdmin("title", "alpha", "Compute", "Pioneer")
	fc.Advance(3 * time.Second)
	v = e.board()
	if v.Founding[2].Class != "Infra Architect" || v.Founding[0].Class != "Compute Pioneer" {
		t.Errorf("titles %q", classes(v.Founding))
	}
	e.mustAdmin("title", "charlie", "--clear")
	fc.Advance(3 * time.Second)
	if got := e.board().Founding[2].Class; got != "Genesis Member" {
		t.Errorf("cleared title leaves %q", got)
	}
}

// TestLeaderboardShield: a founding player whose box holds EoW Founder carries the small gold
// shield on that badge, 40 px tall, with the words it shows as alt text; the badges that have no
// supplied art carry none, and the payload holds no shield for a box without EoW Founder.
func TestLeaderboardShield(t *testing.T) {
	fc := clockAt(beforeDeadline)
	e := newGatewayEnv(t, fc, quietHub)
	t0 := beforeDeadline
	e.seedBox("alpha", "Alpha", t0, "genesis-member", "eow-founder")
	e.seedBox("bravo", "Bravo", t0.Add(time.Minute), "genesis-member", "eow-member")
	e.seedBox("charlie", "Charlie", t0.Add(2*time.Minute), "genesis-member")
	r := e.do("GET", "/api/leaderboard", nil).want(t, 200)
	var raw struct {
		Founding []struct {
			Box    string
			Badges []map[string]any
		}
	}
	r.decode(t, &raw)
	if len(raw.Founding) != 3 {
		t.Fatalf("%d founding rows: %s", len(raw.Founding), r.body)
	}
	for _, row := range raw.Founding {
		for _, b := range row.Badges {
			sh, has := b["shield"]
			if want := b["id"] == "eow-founder"; has != want {
				t.Errorf("%s: %v has a shield %v, want %v", row.Box, b["id"], has, want)
			}
			if !has {
				continue
			}
			want := map[string]any{"png": "/img/badges/art/eow-founder-40.png", "png_2x": "/img/badges/art/eow-founder-40@2x.png",
				"webp": "/img/badges/art/eow-founder-40.webp", "webp_2x": "/img/badges/art/eow-founder-40@2x.webp", "width": 46.0, "height": 40.0, "alt": "EoW Founder"}
			if fmt.Sprint(sh) != fmt.Sprint(want) {
				t.Errorf("%s: shield %v, want %v", row.Box, sh, want)
			}
		}
	}
	if got := raw.Founding[1].Badges[1]["label"]; got != "EoW Member" {
		t.Errorf("bravo's second badge %v", got)
	}
}

// TestLeaderboardSlots: seven rows show at least; with more founding boxes there is a slot for each.
func TestLeaderboardSlots(t *testing.T) {
	fc := newFakeClock()
	fc.set(beforeDeadline.Add(time.Hour))
	e := newGatewayEnv(t, fc, quietHub)
	if v := e.board(); v.Slots != 7 || v.FoundingCount != 0 || len(v.Founding) != 0 || v.Founding == nil || v.Contributors == nil {
		t.Errorf("an empty board: %+v", v)
	}
	for i := range 9 {
		e.seedBox(fmt.Sprintf("box-%d", i), "", beforeDeadline.Add(time.Duration(i)*time.Minute), "genesis-member")
	}
	fc.Advance(3 * time.Second)
	if v := e.board(); v.Slots != 9 || v.FoundingCount != 9 || len(v.Founding) != 9 {
		t.Errorf("nine founding boxes: slots %d, count %d, rows %d", v.Slots, v.FoundingCount, len(v.Founding))
	}
}

// TestLeaderboardRecruitment: recruitment is open until the Genesis deadline and closed after it,
// by the same deadline the badge uses and the gateway's embedded Vancouver zone.
func TestLeaderboardRecruitment(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	for _, tc := range []struct {
		at   time.Time
		open bool
	}{
		{time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), true},
		{time.Date(2027, 1, 1, 6, 59, 59, 0, time.UTC), true}, // 23:59:59 on 31 December in Vancouver, UTC-7
		{time.Date(2027, 1, 1, 7, 0, 0, 0, time.UTC), false},  // midnight
		{time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC), false},
	} {
		fc.set(tc.at)
		e.gw.board.mu.Lock()
		e.gw.board.body = nil // the instants here are a second apart, inside one cache window
		e.gw.board.mu.Unlock()
		if got := e.board().RecruitmentOpen; got != tc.open {
			t.Errorf("at %v recruitment open %v, want %v", tc.at, got, tc.open)
		}
	}
}

// TestLeaderboardContributors: boxes rank by counted calls, then tokens; owner-key calls, test rows,
// refused calls, test boxes and disabled boxes count for nothing; the board holds the top ten, with
// each box's hours online.
func TestLeaderboardContributors(t *testing.T) {
	fc := newFakeClock()
	fc.set(beforeDeadline.Add(2 * time.Hour))
	e := newGatewayEnv(t, fc, quietHub)
	t0 := beforeDeadline
	e.seedBox("busy", "Busy", t0)
	e.seedBox("heavy", "Heavy", t0)
	e.seedBox("tied", "Tied", t0)
	e.seedBox("owner-only", "Owner only", t0)
	e.seedBox("refused", "Refused", t0)
	e.seedBox("test-box", "Test box", t0)
	e.seedBox("off", "Off", t0)
	e.calls("busy", "k-a", 5, 200, 10, 10, false)
	e.calls("heavy", "k-a", 3, 200, 1000, 500, false)
	e.calls("tied", "k-a", 3, 200, 10, 10, false)
	e.calls("owner-only", "owner-owner-only", 50, 200, 1, 1, false) // the box's own owner key
	e.calls("refused", "k-a", 50, 503, 1, 1, false)
	e.calls("refused", "k-a", 50, 200, 1, 1, true) // test rows
	e.calls("test-box", "k-a", 50, 200, 1, 1, false)
	e.calls("off", "k-a", 50, 200, 1, 1, false)
	if err := e.st.DisableBox(t.Context(), "off"); err != nil {
		t.Fatal(err)
	}
	id, err := e.st.OpenConnection(t.Context(), "busy", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.CloseConnection(t.Context(), id, t0.Add(90*time.Minute)); err != nil {
		t.Fatal(err)
	}

	v := e.board()
	type row struct {
		box         string
		calls       int
		tokens      int64
		hours       float64
		rank        int
		displayName string
	}
	var got []row
	for _, c := range v.Contributors {
		got = append(got, row{box: c.Box, calls: c.Calls, tokens: c.Tokens, hours: c.HoursOnline, rank: c.Rank, displayName: c.DisplayName})
	}
	// Heavy and tied both answered 3 calls; heavy served more tokens, so it ranks first of the two.
	want := []row{{"busy", 5, 100, 1.5, 1, "Busy"}, {"heavy", 3, 4500, 0, 2, "Heavy"}, {"tied", 3, 60, 0, 3, "Tied"}}
	if len(got) != len(want) {
		t.Fatalf("contributors %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("contributor %d is %+v, want %+v", i, got[i], want[i])
		}
	}

	// Top ten only.
	for i := range 12 {
		name := fmt.Sprintf("many-%02d", i)
		e.seedBox(name, "", t0)
		e.calls(name, "k-b", 1+i, 200, 1, 1, false)
	}
	fc.Advance(3 * time.Second)
	v = e.board()
	if len(v.Contributors) != 10 || v.Contributors[9].Rank != 10 {
		t.Fatalf("%d contributors, want 10", len(v.Contributors))
	}
	if v.Contributors[0].Box != "many-11" || v.Contributors[1].Box != "many-10" {
		t.Errorf("order %q", []string{v.Contributors[0].Box, v.Contributors[1].Box})
	}
}

// TestLeaderboardCache: like /api/stats, the board is computed at most once in 2 seconds however
// many pages ask, and a response is not stored by the browser.
func TestLeaderboardCache(t *testing.T) {
	fc := newFakeClock()
	fc.set(beforeDeadline)
	e := newGatewayEnv(t, fc, quietHub)
	e.seedBox("alpha", "Alpha", beforeDeadline, "genesis-member")
	for range 5 {
		e.board()
	}
	if n := e.gw.board.computed; n != 1 {
		t.Errorf("computed %d times in one window, want 1", n)
	}
	fc.Advance(statsTTL + time.Millisecond)
	e.board()
	if n := e.gw.board.computed; n != 2 {
		t.Errorf("computed %d times after the window, want 2", n)
	}
	r := e.do("GET", "/api/leaderboard", nil)
	if cc := r.hdr.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	if ct := r.hdr.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q", ct)
	}
}

// TestLeaderboardRouteAndCSP: the apex serves the board with the site's Content-Security-Policy
// (script-src 'self', no inline script), and the page's path reaches the site handler.
func TestLeaderboardRouteAndCSP(t *testing.T) {
	e := localEnv(t)
	for _, path := range []string{"/leaderboard", "/api/leaderboard"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Host = "communitytokens.localhost:8080"
		got := e.serve(r)
		if got.status != 200 {
			t.Fatalf("%s: %d %s", path, got.status, got.body)
		}
		csp := got.hdr.Get("Content-Security-Policy")
		if csp != wantCSP("http://*.communitytokens.localhost:8080") || !strings.Contains(csp, "script-src 'self';") {
			t.Errorf("%s: CSP %q", path, csp)
		}
	}
}

// TestAdminTitle: title BOX "TEXT" sets the text shown as the box's class, at most 24 characters;
// title BOX --clear removes it. The usage lists the command.
func TestAdminTitle(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	e.seedBox("alpha", "Alpha", beforeDeadline)
	if !strings.Contains(AdminUsage, "title BOX \"TEXT\"") || !strings.Contains(AdminUsage, "--clear") {
		t.Errorf("the usage lacks the title command:\n%s", AdminUsage)
	}
	if out := e.mustAdmin("title", "alpha", "Infra Architect"); out != "box alpha titled Infra Architect\n" {
		t.Errorf("title printed %q", out)
	}
	if b, _ := e.st.GetBox(t.Context(), "alpha"); b.Title != "Infra Architect" {
		t.Errorf("stored title %q", b.Title)
	}
	exact := strings.Repeat("é", 24)
	if _, err := e.admin("title", "alpha", exact); err != nil {
		t.Errorf("24 characters refused: %v", err)
	}
	if out := e.mustAdmin("title", "alpha", "--clear"); out != "box alpha title cleared\n" {
		t.Errorf("clear printed %q", out)
	}
	if b, _ := e.st.GetBox(t.Context(), "alpha"); b.Title != "" {
		t.Errorf("title after clear %q", b.Title)
	}
	e.mustAdmin("title", "alpha", "Keeps")
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{[]string{"title", "alpha", strings.Repeat("x", 25)}, "24 characters"},
		{[]string{"title", "alpha", strings.Repeat("é", 25)}, "24 characters"},
		{[]string{"title", "alpha", "  "}, "needs"},
		{[]string{"title", "alpha"}, "needs"},
		{[]string{"title"}, "needs"},
		{[]string{"title", "nobody", "Hello"}, "no box nobody"},
		{[]string{"title", "nobody", "--clear"}, "no box nobody"},
		{[]string{"title", "alpha", "tab\there"}, "control"},
	} {
		out, err := e.admin(tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.msg) || out != "" {
			t.Errorf("admin %q: %q %v, want an error naming %q", tc.args, out, err, tc.msg)
		}
	}
	if b, _ := e.st.GetBox(t.Context(), "alpha"); b.Title != "Keeps" {
		t.Errorf("a refused title changed it to %q", b.Title)
	}
	if err := Admin(t.Context(), e.st, []string{"title", "alpha", "Hi"}, failingWriter{}); err == nil || !strings.Contains(err.Error(), "broken pipe") {
		t.Errorf("title with a failing writer: %v", err)
	}
}
