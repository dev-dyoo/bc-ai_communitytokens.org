package gateway

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// firstLight is the badge for the first three months of 2027. The tests of this package name it here alone.
const firstLight = "first-light"

// The edges of the days that the two badges tell of, in Vancouver: UTC-7 all year in the embedded zone.
var (
	newYear   = time.Date(2027, 1, 1, 0, 0, 0, 0, vancouver)
	aprilOne  = time.Date(2027, 4, 1, 0, 0, 0, 0, vancouver)
	aSecond   = time.Second
	janSecond = time.Date(2027, 1, 2, 10, 0, 0, 0, vancouver)
)

// TestJoinDays: Genesis Member has a last day and no first one, the next badge begins at the second that Genesis
// ends, and no moment belongs to two badges.
func TestJoinDays(t *testing.T) {
	t.Parallel()
	var ends time.Time
	for _, b := range badges.All() {
		if !tellsOfJoining(b) {
			continue
		}
		from, until := joinDays(b.Params)
		if b.ID == genesisBadge && !from.IsZero() {
			t.Errorf("%s begins on %v", b.ID, from)
		}
		if !from.Equal(ends) || !from.Before(until) {
			t.Errorf("%s goes from %v to %v, want it to begin at %v", b.ID, from, until, ends)
		}
		ends = until
	}
	if !ends.Equal(aprilOne) {
		t.Errorf("the last badge ends at %v, want %v", ends, aprilOne)
	}
	for _, c := range []struct {
		at   time.Time
		id   string
		last string
	}{
		{time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC), genesisBadge, "2026-12-31"},
		{newYear.Add(-aSecond), genesisBadge, "2026-12-31"},
		{newYear, firstLight, "2027-03-31"},
		{aprilOne.Add(-aSecond), firstLight, "2027-03-31"},
		{aprilOne, "", ""},
	} {
		b, last, ok := joinBadge(c.at)
		day := ""
		if ok {
			day = last.Format(time.DateOnly)
		}
		if b.ID != c.id || ok != (c.id != "") || day != c.last {
			t.Errorf("at %v a computer that joins receives %q until %q, %v; want %q until %q", c.at, b.ID, day, ok, c.id, c.last)
		}
	}
}

// TestJoinBadgeAtEnrollment: a computer receives the badge of its day as it joins, dated to that moment, and the
// sweep adds no other.
func TestJoinBadgeAtEnrollment(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-aSecond))
	e := newGatewayEnv(t, fc, quietHub)
	for _, c := range []struct {
		box string
		at  time.Time
		id  string
	}{
		{"last-of-december", newYear.Add(-aSecond), genesisBadge},
		{"first-of-january", newYear, firstLight},
		{"last-of-march", aprilOne.Add(-aSecond), firstLight},
		{"first-of-april", aprilOne, ""},
	} {
		fc.Advance(c.at.Sub(fc.Now()))
		e.enroll(c.box, noGPU(c.box+"-host"), "")
		var want []string
		if c.id != "" {
			want = []string{c.id}
		}
		wantHeld(t, e, c.box, want...) // at Confirm, before any sweep
		if c.id != "" {
			wantAt(t, e, c.box, c.id, c.at)
		}
		e.hub.sweepBadges(t.Context())
		wantHeld(t, e, c.box, want...)
	}
}

// TestJoinBadgeFoundBySweep: a computer that joined before the release that brought the badge receives it from the
// first sweep, with the moment it joined, whenever that sweep is.
func TestJoinBadgeFoundBySweep(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, clockAt(aprilOne.AddDate(0, 1, 0)), quietHub)
	e.seedBox("early", "", newYear.Add(-aSecond), genesisBadge)
	e.seedBox("bright", "", newYear)
	e.seedBox("spring", "", aprilOne)
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "early", genesisBadge)
	wantHeld(t, e, "bright", firstLight)
	wantAt(t, e, "bright", firstLight, newYear)
	wantHeld(t, e, "spring")
}

// TestJoinBadgeStays: a computer that enrolls again with its owner key keeps the day it joined and so its badge,
// under a new display name too. One that left and comes back joins on the day it comes back.
func TestJoinBadgeStays(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-time.Hour))
	e := newGatewayEnv(t, fc, quietHub)
	founder := e.enroll("founder", noGPU("founder-host"), "")
	fc.Advance(janSecond.Sub(fc.Now()))
	bright := e.enroll("bright", noGPU("bright-host"), "Bright")
	e.enrollWith("founder", noGPU("founder-host"), "Founder", proof{ownerKey: founder.ownerKey})
	wantHeld(t, e, "founder", genesisBadge)

	fc.Advance(aprilOne.Add(time.Hour).Sub(fc.Now()))
	e.enrollWith("bright", noGPU("bright-host"), "Brighter", proof{ownerKey: bright.ownerKey})
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "bright", firstLight)
	wantAt(t, e, "bright", firstLight, janSecond)

	e.mustAdmin("release-name", "bright")
	e.enroll("bright", noGPU("bright-host"), "")
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "bright")
}

// TestJoinBadgeAfterLeaving: a founding member that leaves and comes back in January has the badge of January
// alone, so nobody holds both.
func TestJoinBadgeAfterLeaving(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-time.Hour))
	e := newGatewayEnv(t, fc, quietHub)
	e.enroll("founder", noGPU("founder-host"), "")
	wantHeld(t, e, "founder", genesisBadge)
	e.mustAdmin("release-name", "founder")
	fc.Advance(janSecond.Sub(fc.Now()))
	e.enroll("founder", noGPU("founder-host"), "")
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "founder", firstLight)
}

// TestJoinBadgeAtConfirm: a computer joins when its owner presses Confirm. Whoever began in December and confirms in
// January has the badge of January, and keeps it when the gateway's clock is put back a minute into December.
func TestJoinBadgeAtConfirm(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-time.Minute))
	e := newGatewayEnv(t, fc, quietHub)
	en := e.begin("bright", noGPU("bright-host"), "")
	fc.Advance(time.Minute)
	e.confirm(en.code, en.browser).want(t, http.StatusOK)
	wantHeld(t, e, "bright", firstLight)
	fc.Advance(-time.Minute)
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "bright", firstLight)
	wantAt(t, e, "bright", firstLight, newYear)
}

// TestJoinBadgeAfterOwnerLeaves: a founding member whose owner takes it off the network and brings it back in
// February has First Light alone. One that stays keeps Genesis Member through all sweeps and a new release.
func TestJoinBadgeAfterOwnerLeaves(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-aSecond))
	e := newGatewayEnv(t, fc, quietHub)
	gone := e.enroll("gone", noGPU("gone-host"), "")
	e.enroll("stays", noGPU("stays-host"), "")
	fc.Advance(newYear.AddDate(0, 1, 9).Sub(fc.Now()))
	e.wantLeft(e.leave("gone", gone.ownerKey, gone.token), "gone", false)
	e.enroll("gone", noGPU("gone-host"), "")
	e.hub.sweepBadges(t.Context())
	wantHeld(t, e, "gone", firstLight)
	wantHeld(t, e, "stays", genesisBadge)
	wantAt(t, e, "stays", genesisBadge, newYear.Add(-aSecond))
}

// TestHomeJoiningLine: the landing page offers the badge of the day by the gateway's clock, in the words of each,
// and from April it offers none. Whoever joins from January on reads of no founding members.
func TestHomeJoiningLine(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-aSecond))
	e := newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.Site = web.Handler() })
	const founding, light = "Computers that join by 31 December 2026 are founding members.", "Computers that join by 31 March 2027 wear the First Light badge."
	tags := map[string]bool{}
	for _, c := range []struct {
		at              time.Time
		founding, light int
	}{{newYear.Add(-aSecond), 2, 0}, {newYear, 0, 2}, {aprilOne.Add(-aSecond), 0, 2}, {aprilOne, 0, 0}} {
		fc.Advance(c.at.Sub(fc.Now()))
		r := e.do("GET", "/", nil).want(t, http.StatusOK)
		page := string(r.body)
		if f, l := strings.Count(page, founding), strings.Count(page, light); f != c.founding || l != c.light {
			t.Errorf("at %v the page has the founding line %d times and the other %d times, want %d and %d", c.at, f, l, c.founding, c.light)
		}
		if c.founding == 0 && (strings.Contains(page, "founding member") || strings.Contains(page, "Genesis")) {
			t.Errorf("at %v the page still tells of founding members", c.at)
		}
		tags[r.hdr.Get("ETag")] = true
	}
	if len(tags) != 4 { // a browser asks again for the page of the day before, and the new year has its greeting
		t.Errorf("%d ETags for four pages", len(tags))
	}
}

// TestLeaderboardJoining: the board names the badge that a computer receives which joins now, with its last day, and
// none from April. The Hall of Fame holds the founding players alone.
func TestLeaderboardJoining(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-statsTTL)) // the board is read again after this time
	e := newGatewayEnv(t, fc, quietHub)
	e.seedBox("founder", "", newYear.Add(-time.Hour), genesisBadge)
	e.seedBox("bright", "", newYear, firstLight)
	for _, c := range []struct {
		at   time.Time
		want *joiningView
	}{
		{newYear.Add(-statsTTL), &joiningView{ID: genesisBadge, Label: "Genesis Member", LastDay: "2026-12-31"}},
		{newYear, &joiningView{ID: firstLight, Label: "First Light", LastDay: "2027-03-31"}},
		{aprilOne, nil},
	} {
		fc.Advance(c.at.Sub(fc.Now()))
		v := e.board()
		if (v.Joining == nil) != (c.want == nil) || (c.want != nil && *v.Joining != *c.want) {
			t.Errorf("at %v the board offers %+v, want %+v", c.at, v.Joining, c.want)
		}
		if len(v.Founding) != 1 || v.Founding[0].Box != "founder" {
			t.Errorf("at %v the founding players are %+v", c.at, v.Founding)
		}
	}
}

// TestJoinBadgeNoHeroLine: the last line of a hero says when it joined, so no line tells of the badge for it.
func TestJoinBadgeNoHeroLine(t *testing.T) {
	t.Parallel()
	for _, id := range []string{genesisBadge, firstLight} {
		as := []store.Award{{Badge: id, AwardedAt: janSecond}}
		if got := heroBadgeLine(as, janSecond.Add(time.Hour)); got != "" {
			t.Errorf("%s: a line says %q", id, got)
		}
	}
}

// TestJoinBadgeOnPages: the badge shows on the card of its box like any other, in the activity and among the
// awards that the pages read.
func TestJoinBadgeOnPages(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, clockAt(janSecond), quietHub)
	e.enroll("bright", noGPU("bright-host"), "")
	var card struct {
		Badges []struct {
			ID, Label string
			Image2x   string `json:"image_2x"`
		}
	}
	e.do("GET", "/api/boxes/bright", nil).want(t, 200).decode(t, &card)
	if len(card.Badges) != 1 || card.Badges[0].Label != "First Light" || card.Badges[0].Image2x != "/img/badges/"+firstLight+"@2x.png" {
		t.Errorf("the card has %+v", card.Badges)
	}
	var feed struct {
		Events []struct{ Kind, Badge string }
	}
	e.do("GET", "/api/activity", nil).want(t, 200).decode(t, &feed)
	if !slices.ContainsFunc(feed.Events, func(ev struct{ Kind, Badge string }) bool { return ev.Badge == firstLight }) {
		t.Errorf("the activity lacks the award: %+v", feed.Events)
	}
}
