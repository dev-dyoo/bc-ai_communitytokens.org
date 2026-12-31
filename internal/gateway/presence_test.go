package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// presenceEnv is a gateway on a fake clock with two boxes, alice and bob.
type presenceEnv struct {
	*gwEnv
	fc    *fakeClock
	alice string // the owner key of alice
	bob   string
}

func newPresenceEnv(t *testing.T) *presenceEnv {
	t.Helper()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	return &presenceEnv{gwEnv: e, fc: fc, alice: e.enroll("alice", testCard("h-alice"), "Alice's Mac").ownerKey,
		bob: e.enroll("bob", testCard("h-bob"), "").ownerKey}
}

const (
	pageOne = "aaaaaaaaaaaaaaaa"
	pageTwo = "bbbbbbbbbbbbbbbb"
)

// passFor turns sharing on for box in a browser of its own and returns the pass that browser holds.
func (e *presenceEnv) passFor(box, key string) string {
	e.t.Helper()
	var v struct {
		Pass   string    `json:"pass"`
		EndsAt time.Time `json:"ends_at"`
	}
	e.do("POST", "/api/presence", map[string]string{"box": box}, "Authorization", "Bearer "+key).want(e.t, http.StatusOK).decode(e.t, &v)
	if !strings.HasPrefix(v.Pass, prefixSecret) || !v.EndsAt.Equal(e.fc.Now().Add(presencePassTTL)) {
		e.t.Fatalf("sharing for %s: %+v", box, v)
	}
	return v.Pass
}

// share is passFor and the first word of that browser's page.
func (e *presenceEnv) share(box, key, page, status string) string {
	e.t.Helper()
	pass := e.passFor(box, key)
	e.renew(pass, page, status).want(e.t, http.StatusOK)
	return pass
}

func (e *presenceEnv) renew(pass, page, status string) apiResp {
	e.t.Helper()
	return e.do("PUT", "/api/presence", map[string]string{"page": page, "status": status}, "Authorization", "Bearer "+pass)
}

// stop ends the sharing of the browser that holds pass; with a page, that page alone.
func (e *presenceEnv) stop(pass, page string) apiResp {
	e.t.Helper()
	path := "/api/presence"
	if page != "" {
		path += "?page=" + page
	}
	return e.do("DELETE", path, nil, "Authorization", "Bearer "+pass)
}

// wantOwner checks the owner's status on the box's card and in the list, where "" is no field.
func (e *presenceEnv) wantOwner(what, box, want string) {
	e.t.Helper()
	var one map[string]any
	e.do("GET", "/api/boxes/"+box, nil).want(e.t, http.StatusOK).decode(e.t, &one)
	var all []map[string]any
	e.do("GET", "/api/boxes", nil).want(e.t, http.StatusOK).decode(e.t, &all)
	i := slices.IndexFunc(all, func(c map[string]any) bool { return c["name"] == box })
	if i < 0 {
		e.t.Fatalf("%s: the list has no %s", what, box)
	}
	for where, c := range map[string]map[string]any{"card": one, "list": all[i]} {
		got, ok := c["owner_status"]
		if want == "" && ok || want != "" && got != want {
			e.t.Errorf("%s: the %s of %s has owner_status %v (there %v), want %q", what, where, box, got, ok, want)
		}
	}
}

// heldInMemory is how many boxes' owners the gateway holds a status of.
func (e *presenceEnv) heldInMemory() int {
	p := &e.gw.presence
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.boxes)
}

// TestPresenceOnAndOff (#436, ADR 0070): an owner shows no status until they share one. Then the
// card and the list say online or away beside the box's own status, and a stop shows at once,
// with no wait for the cards' two-second cache.
func TestPresenceOnAndOff(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	e.wantOwner("before anyone shares", "alice", "")
	pass := e.passFor("alice", e.alice)
	e.wantOwner("a pass alone, whose answer the browser may never get", "alice", "")
	e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	e.wantOwner("sharing", "alice", "online")
	e.wantOwner("sharing", "bob", "")
	e.renew(pass, pageOne, "away").want(t, http.StatusOK)
	e.wantOwner("away", "alice", "away")
	var c cardView
	e.do("GET", "/api/boxes/alice", nil).want(t, http.StatusOK).decode(t, &c)
	if c.Status != "offline" {
		t.Errorf("the owner's status changed the box's to %q", c.Status)
	}
	e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	e.wantOwner("back", "alice", "online")
	if r := e.stop(pass, "").want(t, http.StatusOK); strings.Contains(string(r.body), "owner_status") {
		t.Errorf("after the stop: %s", r.body)
	}
	e.wantOwner("stopped", "alice", "")
}

// TestPresenceRefusals: only the box's own owner key turns sharing on, only the pass it gave
// renews it, and a refused request leaves no status behind.
func TestPresenceRefusals(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	e.addKey("key_consumer", "ctk_consumer", "", false)
	on := func(key string, body map[string]string) apiResp {
		if key == "" {
			return e.do("POST", "/api/presence", body)
		}
		return e.do("POST", "/api/presence", body, "Authorization", "Bearer "+key)
	}
	good, unknown := map[string]string{"box": "alice"}, map[string]string{"box": "nosuchbox"}
	on("", good).wantError(t, http.StatusUnauthorized, "invalid key")
	on("ctk_nobody", good).wantError(t, http.StatusUnauthorized, "invalid key")
	on("ctk_consumer", good).wantError(t, http.StatusForbidden, "owner key")
	on(e.bob, good).wantError(t, http.StatusForbidden, "owner key")
	on(e.alice, unknown).wantError(t, http.StatusForbidden, "owner key")
	e.addKey("key_earlier", "ctk_earlier", "alice", false) // names the box, and is not the one the box names
	on("ctk_earlier", good).wantError(t, http.StatusForbidden, "owner key")
	if a, b := errMessage(t, string(on(e.bob, good).body)), errMessage(t, string(on(e.alice, unknown).body)); a != b {
		t.Errorf("another box's key reads %q and an unknown box %q", a, b)
	}
	e.do("POST", "/api/presence", good, "Authorization", "Bearer "+e.alice, "Content-Type", "text/plain").want(t, http.StatusUnsupportedMediaType)
	pass := e.passFor("alice", e.alice)
	for _, status := range []string{"", "offline", "busy", "Online"} {
		e.renew(pass, pageOne, status).wantError(t, http.StatusBadRequest, "status must be")
	}
	for _, page := range []string{"", "short", strings.Repeat("a", 33), "AAAAAAAAAAAAAAAA", "aaaaaaaa/aaaaaaa"} {
		e.renew(pass, page, "online").wantError(t, http.StatusBadRequest, "page must be")
	}
	if n := e.heldInMemory(); n != 0 {
		t.Fatalf("refused requests left %d statuses", n)
	}

	e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	const ended = "sharing has ended"
	// other is pass with one character changed: in the MAC, in its end, and in the browser's name.
	other := func(at int) string {
		c := "a"
		if pass[at] == 'a' {
			c = "b"
		}
		return pass[:at] + c + pass[at+1:]
	}
	const macChars = presenceMACLen * 8 / 5
	for _, bad := range []string{"", "cts_", e.alice, e.bob, other(len(prefixSecret)), other(len(prefixSecret) + macChars + 11), other(len(prefixSecret) + macChars + 20), pass[:len(pass)-8], pass + "aaaaaaaa", strings.Replace(pass, "cts_", "ctk_", 1)} {
		if bad == "" {
			e.do("PUT", "/api/presence", map[string]string{"page": pageTwo, "status": "away"}).wantError(t, http.StatusUnauthorized, ended)
			e.do("DELETE", "/api/presence", nil).wantError(t, http.StatusUnauthorized, ended)
			continue
		}
		e.renew(bad, pageTwo, "away").wantError(t, http.StatusUnauthorized, ended)
		e.stop(bad, "").wantError(t, http.StatusUnauthorized, ended)
	}
	// A name with no box has no key either, so anyone can work out a MAC for it.
	e.renew(newPresencePass("ghost", "aaaaaaaaaa", "", e.fc.Now().Add(time.Hour)), pageTwo, "online").wantError(t, http.StatusUnauthorized, ended)
	e.stop(pass, "no").wantError(t, http.StatusBadRequest, "page must be")
	e.wantOwner("after the refusals", "alice", "online")
}

// TestPresenceExpires: a status lasts while a page renews it and the gateway forgets it three
// minutes after the last renewal, by its own clock. What it forgets leaves its memory too.
func TestPresenceExpires(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	pass := e.share("alice", e.alice, pageOne, "online")
	for range 10 {
		e.fc.Advance(time.Minute)
		e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	}
	e.fc.Advance(3*time.Minute - time.Second)
	e.wantOwner("just before the end", "alice", "online")
	e.fc.Advance(time.Second)
	e.wantOwner("three minutes without a renewal", "alice", "")
	if n := e.heldInMemory(); n != 0 {
		t.Errorf("the gateway still holds %d statuses", n)
	}
	// A laptop that slept for hours renews: the owner is here now, and the hours leave no mark.
	e.fc.Advance(5 * time.Hour)
	e.renew(pass, pageOne, "away").want(t, http.StatusOK)
	e.wantOwner("back from sleep", "alice", "away")

	// Nobody asks for alice's card again. Another owner's word clears what has ended.
	e.fc.Advance(3 * time.Minute)
	e.share("bob", e.bob, pageOne, "online")
	if n := e.heldInMemory(); n != 1 {
		t.Errorf("the gateway holds %d statuses, want bob's alone", n)
	}
}

// TestPresencePages: closing one page keeps the status while another renews it. Closing the last
// ends it after a few seconds, which a step from one page of the site to the next fits in.
func TestPresencePages(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	pass := e.share("alice", e.alice, pageOne, "online")
	e.renew(pass, pageTwo, "online").want(t, http.StatusOK)
	e.stop(pass, pageOne).want(t, http.StatusOK)
	e.fc.Advance(presenceCloseGrace)
	e.wantOwner("one of two pages closed", "alice", "online")

	e.stop(pass, pageTwo).want(t, http.StatusOK)
	e.renew(pass, pageTwo, "online").want(t, http.StatusOK) // sent before the close, and late
	e.wantOwner("the last page closed a moment ago", "alice", "online")
	e.fc.Advance(presenceCloseGrace)
	e.wantOwner("the last page closed", "alice", "")

	e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	e.stop(pass, pageOne).want(t, http.StatusOK)
	e.renew(pass, "cccccccccccccccc", "online").want(t, http.StatusOK) // the page the link opened
	e.fc.Advance(presenceCloseGrace)
	e.wantOwner("from one page to the next", "alice", "online")
	e.stop(pass, "cccccccccccccccc").want(t, http.StatusOK)
	e.fc.Advance(presenceCloseGrace)
	e.wantOwner("left again", "alice", "")

	// A page opened and left at once: its goodbye arrives before its first word.
	e.stop(pass, pageOne).want(t, http.StatusOK)
	e.wantOwner("the goodbye of a page that said nothing", "alice", "")
	e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	e.wantOwner("its first word, late", "alice", "")
	e.renew(pass, pageTwo, "online").want(t, http.StatusOK)
	e.wantOwner("a page that is open", "alice", "online")
}

// TestPresenceBrowsers: the pages of one browser share its latest word, and with two browsers
// online stands over away. Turning one off ends that one at once, a renewal it sent before
// included, and leaves the other.
func TestPresenceBrowsers(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	laptop := e.share("alice", e.alice, pageOne, "online")
	e.renew(laptop, pageTwo, "away").want(t, http.StatusOK)
	e.wantOwner("one browser, two pages", "alice", "away")
	phone := e.share("alice", e.alice, pageOne, "online") // the same page id in another browser
	e.wantOwner("the phone online, the laptop away", "alice", "online")

	if r := e.stop(phone, "").want(t, http.StatusOK); !strings.Contains(string(r.body), `"owner_status":"away"`) {
		t.Errorf("the stop on the phone says nothing of the laptop: %s", r.body)
	}
	e.wantOwner("the phone turned off", "alice", "away")
	e.renew(phone, pageOne, "online").wantError(t, http.StatusUnauthorized, "sharing has ended")
	e.wantOwner("a late renewal from the phone", "alice", "away")
	e.stop(laptop, "").want(t, http.StatusOK)
	e.wantOwner("both turned off", "alice", "")
	e.share("alice", e.alice, pageOne, "online")
	e.wantOwner("on again", "alice", "online")
}

// TestPresenceGoesWithTheBox: a status belongs to the owner key that turned it on. A new owner
// key, a released and re-enrolled name, a disabled box and a disabled key each end it.
func TestPresenceGoesWithTheBox(t *testing.T) {
	t.Parallel()
	const ended = "sharing has ended"
	t.Run("rotated key", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		pass := e.share("alice", e.alice, pageOne, "online")
		e.mustAdmin("rotate-owner-key", "alice")
		e.wantOwner("a new owner key", "alice", "")
		e.renew(pass, pageOne, "online").wantError(t, http.StatusUnauthorized, ended)
		e.wantOwner("the old pass", "alice", "")
	})
	t.Run("the old key's last renewal lands after the new key turned sharing on", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		old := e.ownerKeyID("alice")
		pass := e.passFor("alice", strings.TrimSpace(e.mustAdmin("rotate-owner-key", "alice")))
		e.gw.presence.renew("alice", old, "oldbrowser", pageOne, personAway, e.fc.Now()) // its pass was checked before the rotation
		e.renew(pass, pageTwo, "online").want(t, http.StatusOK)
		e.wantOwner("the new key", "alice", "online")
	})
	t.Run("released name", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		pass := e.share("alice", e.alice, pageOne, "online")
		e.mustAdmin("release-name", "alice")
		e.renew(pass, pageOne, "online").wantError(t, http.StatusUnauthorized, ended)
		next := e.enroll("alice", testCard("h-next"), "").ownerKey
		e.wantOwner("the next holder of the name", "alice", "")
		e.renew(pass, pageOne, "online").wantError(t, http.StatusUnauthorized, ended)
		e.share("alice", next, pageTwo, "away")
		e.wantOwner("the next holder shares", "alice", "away")
	})
	t.Run("released and enrolled between two renewals", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		e.share("alice", e.alice, pageOne, "online")
		e.mustAdmin("release-name", "alice")
		e.enroll("alice", testCard("h-next"), "")
		e.wantOwner("the next holder of the name", "alice", "")
	})
	t.Run("disabled box", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		pass := e.share("alice", e.alice, pageOne, "online")
		e.mustAdmin("disable-box", "alice")
		e.do("GET", "/api/boxes/alice", nil).want(t, http.StatusNotFound)
		if r := e.do("GET", "/api/boxes", nil).want(t, http.StatusOK); strings.Contains(string(r.body), "owner_status") {
			t.Errorf("the list shows the owner of a disabled box: %s", r.body)
		}
		e.renew(pass, pageOne, "online").wantError(t, http.StatusUnauthorized, ended)
		if n := e.heldInMemory(); n != 0 {
			t.Errorf("the gateway still holds %d statuses", n)
		}
	})
	t.Run("disabled key", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		pass := e.share("alice", e.alice, pageOne, "online")
		e.mustAdmin("disable-key", e.ownerKeyID("alice"))
		e.renew(pass, pageOne, "online").wantError(t, http.StatusUnauthorized, ended)
		e.wantOwner("the key is off", "alice", "")
	})
	t.Run("switched-off box", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		e.share("alice", e.alice, pageOne, "online")
		e.mustAdmin("box-off", "alice")
		e.wantOwner("the box rests and its owner is here", "alice", "online")
	})
	t.Run("test box", func(t *testing.T) {
		t.Parallel()
		e := newPresenceEnv(t)
		e.share("test-rig", e.enroll("test-rig", testCard("h-test"), "").ownerKey, pageOne, "online")
		if r := e.do("GET", "/api/boxes", nil).want(t, http.StatusOK); strings.Contains(string(r.body), "owner_status") {
			t.Errorf("the public list shows a test box's owner: %s", r.body)
		}
	})
}

// TestPresencePassEnds: a browser's pass renews for 90 days. After that its owner goes online again with the
// key, and Offline still works for a page that stayed open.
func TestPresencePassEnds(t *testing.T) {
	t.Parallel()
	if presencePassTTL != 90*24*time.Hour {
		t.Errorf("a pass lasts %v, and the pages say 90 days", presencePassTTL)
	}
	e := newPresenceEnv(t)
	pass := e.share("alice", e.alice, pageOne, "online")
	e.fc.Advance(presencePassTTL - time.Second)
	e.renew(pass, pageOne, "online").want(t, http.StatusOK)
	e.fc.Advance(time.Second)
	e.renew(pass, pageOne, "online").wantError(t, http.StatusUnauthorized, "sharing has ended")
	e.freshPass(pass, "alice").wantError(t, http.StatusUnauthorized, "sharing has ended")
	e.wantOwner("still held from the last renewal", "alice", "online")
	e.stop(pass, "").want(t, http.StatusOK)
	e.wantOwner("stopped with an old pass", "alice", "")
}

// freshPass asks for a new pass with the one that a browser holds.
func (e *presenceEnv) freshPass(pass, box string) apiResp {
	e.t.Helper()
	return e.do("POST", "/api/presence", map[string]string{"box": box}, "Authorization", "Bearer "+pass)
}

// TestPresenceFreshPass (ADR 0104): a pass that still holds gives a fresh one, good for 90 days from now, so an
// owner who visits stays signed in without the key. It speaks for the same browser, and starts no status by itself.
func TestPresenceFreshPass(t *testing.T) {
	t.Parallel()
	const ended = "sharing has ended"
	e := newPresenceEnv(t)
	fresh := func(pass string) string {
		t.Helper()
		var v struct {
			Pass   string    `json:"pass"`
			EndsAt time.Time `json:"ends_at"`
		}
		e.freshPass(pass, "alice").want(t, http.StatusOK).decode(t, &v)
		if !strings.HasPrefix(v.Pass, prefixSecret) || v.Pass == pass || !v.EndsAt.Equal(e.fc.Now().Add(presencePassTTL)) {
			t.Fatalf("a fresh pass ends at %v, want %v", v.EndsAt, e.fc.Now().Add(presencePassTTL))
		}
		return v.Pass
	}
	first := e.passFor("alice", e.alice)
	e.fc.Advance(60 * 24 * time.Hour)
	second := fresh(first)
	e.wantOwner("a fresh pass alone", "alice", "")
	e.fc.Advance(60 * 24 * time.Hour)
	e.renew(first, pageOne, "online").wantError(t, http.StatusUnauthorized, ended)
	e.renew(second, pageOne, "online").want(t, http.StatusOK)
	third := fresh(second)
	e.renew(third, pageTwo, "away").want(t, http.StatusOK)
	e.wantOwner("two pages of one browser, one of them with the older pass", "alice", "away")
	if r := e.stop(third, "").want(t, http.StatusOK); strings.Contains(string(r.body), "owner_status") {
		t.Errorf("the stop left the older pass of the same browser: %s", r.body)
	}

	for what, r := range map[string]apiResp{
		"another box":     e.freshPass(third, "bob"),
		"an unknown box":  e.freshPass(third, "nosuchbox"),
		"no box":          e.freshPass(third, ""),
		"a changed pass":  e.freshPass(third[:len(third)-8], "alice"),
		"a secret's look": e.freshPass(prefixSecret+"aaaa", "alice"),
	} {
		if r.status != http.StatusUnauthorized && r.status != http.StatusForbidden {
			t.Errorf("%s: %d", what, r.status)
		}
	}
	e.mustAdmin("rotate-owner-key", "alice")
	e.freshPass(third, "alice").wantError(t, http.StatusUnauthorized, ended)
}

// TestPresenceOnlineAgain (ADR 0104): an owner who went offline comes back at once with the pass their browser kept.
// What the browser sent before that, and what arrives late, changes nothing.
func TestPresenceOnlineAgain(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	pass := e.share("alice", e.alice, pageOne, "online")
	e.stop(pass, "").want(t, http.StatusOK)
	var v struct {
		Pass string `json:"pass"`
	}
	e.freshPass(pass, "alice").want(t, http.StatusOK).decode(t, &v)
	e.wantOwner("signed in, and still offline", "alice", "")
	e.renew(v.Pass, pageOne, "online").want(t, http.StatusOK)
	e.wantOwner("online again within the three minutes", "alice", "online")
	e.renew(pass, pageOne, "away").wantError(t, http.StatusUnauthorized, "sharing has ended")
	e.stop(pass, "").want(t, http.StatusOK)
	e.wantOwner("a late word and a late goodbye from before", "alice", "online")
	e.stop(v.Pass, "").want(t, http.StatusOK)
	e.wantOwner("offline once more", "alice", "")

	for range presencePerMinute + 5 {
		e.freshPass(v.Pass, "alice")
	}
	e.freshPass(v.Pass, "alice").want(t, http.StatusTooManyRequests)
}

// TestPresenceBounds: many tabs and many browsers of one owner hold a bounded number of entries,
// the newest ones, and too many requests in a minute get 429 while Stop still works.
func TestPresenceBounds(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	at := e.fc.Now()
	p := &e.gw.presence
	var browsers, pages []string
	for i := range 3 * maxPresenceBrowsers {
		browsers, pages = append(browsers, fmt.Sprintf("browser%03d", i)), nil
		for j := range 3 * maxPresencePages {
			pages = append(pages, fmt.Sprintf("page%012d", j))
			p.renew("alice", "k1", browsers[i], pages[j], personOnline, at)
			at = at.Add(time.Millisecond)
		}
	}
	held := p.boxes["alice"].browsers
	if got, want := slices.Sorted(maps.Keys(held)), browsers[len(browsers)-maxPresenceBrowsers:]; !slices.Equal(got, want) {
		t.Fatalf("held browsers %q, want the newest %q", got, want)
	}
	if got, want := slices.Sorted(maps.Keys(held[browsers[len(browsers)-1]].pages)), pages[len(pages)-maxPresencePages:]; !slices.Equal(got, want) {
		t.Errorf("held pages %q, want the newest %q", got, want)
	}

	pass := e.share("bob", e.bob, pageOne, "online")
	limited := 0
	for range presencePerMinute + 5 {
		if r := e.renew(pass, pageOne, "online"); r.status == http.StatusTooManyRequests {
			limited++
			if r.hdr.Get("Retry-After") != "60" {
				t.Errorf("Retry-After %q", r.hdr.Get("Retry-After"))
			}
		}
	}
	if limited == 0 {
		t.Error("no renewal was refused")
	}
	e.do("POST", "/api/presence", map[string]string{"box": "bob"}, "Authorization", "Bearer "+e.bob).
		want(t, http.StatusTooManyRequests)
	e.stop(pass, "").want(t, http.StatusOK)
	e.wantOwner("stopped past the limit", "bob", "")
	e.fc.Advance(time.Minute)
	e.share("bob", e.bob, pageOne, "online")
}

// TestPresenceFlood: every word of a page is one call of its network address (ADR 0102). An owner of three boxes with five
// open pages says 15 a minute, so 15 a minute are enough for them, and each page that opens or closes says three more.
// Past the limit a word and an Offline alike get 429, and the page says that the server has not taken it.
func TestPresenceFlood(t *testing.T) {
	t.Parallel()
	e := newPresenceEnv(t)
	carol := e.enroll("carol", testCard("h-carol"), "").ownerKey
	passes := []string{e.passFor("alice", e.alice), e.passFor("bob", e.bob), e.passFor("carol", carol)}
	const pages = 5
	e.mustAdmin("ip-rate", strconv.Itoa(len(passes)*pages))
	say := func(method, path, pass string, body any) apiResp {
		return e.do(method, path, body, "Authorization", "Bearer "+pass, "X-Forwarded-For", "203.0.113.9")
	}
	word := func(page int) map[string]string {
		return map[string]string{"page": fmt.Sprintf("page%012d", page), "status": personOnline}
	}
	for minute := range 10 {
		for page := range pages {
			for i, pass := range passes {
				if got := say("PUT", "/api/presence", pass, word(page)); got.status != http.StatusOK {
					t.Fatalf("minute %d, page %d, box %d: status %d", minute+1, page+1, i+1, got.status)
				}
			}
		}
		if minute < 9 {
			e.fc.Advance(time.Minute)
		}
	}
	say("PUT", "/api/presence", passes[0], word(0)).wantError(t, http.StatusTooManyRequests, "rate limit exceeded")
	say("DELETE", "/api/presence", passes[0], nil).wantError(t, http.StatusTooManyRequests, "rate limit exceeded")
	e.wantOwner("an Offline that met the limit", "alice", personOnline)
	e.fc.Advance(12 * time.Second) // three calls come back
	for _, pass := range passes {
		say("DELETE", "/api/presence?page=page000000000000", pass, nil).want(t, http.StatusOK)
	}
}

// TestPresenceLeavesNoTrace: a status reaches neither the database, the activity, the other public
// answers, the MCP tools nor the log, and no answer says when someone was here. A restarted gateway
// shows nobody until their page renews.
//
// Serial: it replaces the process's log output.
func TestPresenceLeavesNoTrace(t *testing.T) {
	e := newPresenceEnv(t)
	var logged lockedLog
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	before := e.dump()
	pass := e.share("alice", e.alice, pageOne, "online")
	e.renew(pass, pageOne, "away").want(t, http.StatusOK)
	e.stop(pass, pageOne).want(t, http.StatusOK)
	e.renew(pass, pageTwo, "away").want(t, http.StatusOK)
	if after := e.dump(); after != before {
		t.Errorf("sharing changed the database:\n%s\nto\n%s", before, after)
	}
	if b := logged.bytes(); len(b) != 0 {
		t.Errorf("sharing logged %s", b)
	}
	e.wantOwner("sharing", "alice", "away")
	for _, path := range []string{"/api/leaderboard", "/api/stats", "/api/ledger", "/api/activity", "/api/site", "/api/constellation",
		"/api/vouches?subject_type=box&subject_id=alice"} {
		if r := e.do("GET", path, nil).want(t, http.StatusOK); bytes.Contains(r.body, []byte("owner_status")) || bytes.Contains(r.body, []byte(`"away"`)) {
			t.Errorf("%s carries the status: %s", path, r.body)
		}
	}
	for tool, args := range map[string]string{"ct_list_boxes": `{}`, "ct_get_box": `{"name":"alice"}`} {
		r := mcpRaw(t, e.gwEnv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`).want(t, 200)
		if !bytes.Contains(r.body, []byte("alice")) || bytes.Contains(r.body, []byte("owner_status")) {
			t.Errorf("%s: %s", tool, r.body)
		}
	}
	var renewed map[string]any
	e.renew(pass, pageTwo, "away").want(t, http.StatusOK).decode(t, &renewed)
	if b, _ := json.Marshal(renewed); string(b) != `{"owner_status":"away"}` {
		t.Errorf("a renewal answers %s", b)
	}

	// The next process, on the same database.
	h := NewHub(t.Context(), e.st, e.fc.Now)
	h.After = e.fc.After
	t.Cleanup(h.Close)
	next := NewGateway(h, NewProxy(h))
	if got := next.presence.status("alice", e.ownerKeyID("alice"), e.fc.Now()); got != "" {
		t.Errorf("a restarted gateway says %q", got)
	}
	if _, ok, err := next.presencePass(t.Context(), pass, false); !ok || err != nil {
		t.Error("a restarted gateway refuses the pass, so an open page could not renew")
	}
}

// TestPresenceStatusesOnce: the statuses a person can share are these two; a room's presence (#46)
// takes the same ones.
func TestPresenceStatusesOnce(t *testing.T) {
	t.Parallel()
	if !slices.Equal(personStatuses, []string{"online", "away"}) {
		t.Errorf("statuses %q", personStatuses)
	}
}
