package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// TestRateLimitForOneKey: admin rate-limit --key ID PER_MIN PER_DAY --for DURATION gives one key
// its own limit until an end time, within capTTL (2 s). With 200 a minute on one key, its 121st
// call in a minute is admitted while a second key's is refused, on a box's address and on the
// unified address. A key's own limit may sit below the gateway-wide one. After the end time on
// the test clock, the key falls back to the gateway-wide limit, and --clear ends a limit early.
// /api/site still reports the gateway-wide limit alone.
func TestRateLimitForOneKey(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	fc := clockAt(t0)
	e := newGatewayEnv(t, fc)
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	e.addKey("key_busy", "ctk_busy", "", false)
	e.addKey("key_other", "ctk_other", "", false)
	e.addKey("key_slow", "ctk_slow", "", false)
	body := chatBody("qwen4:35b-a3b", "hi", false)
	unified := func(key string) apiResp {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		r.Host = "gateway.communitytokens.org"
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		return e.serve(r)
	}
	// box calls n times on the box's address, each admitted and answered 503 "box offline": the
	// box has no agent, and the limit counts a call before it looks for one.
	box := func(key string, n int) {
		t.Helper()
		for range n {
			expectError(t, e.post("sevslaptop", key, body), 503, "box offline")
		}
	}
	refused := func(key, when string) {
		t.Helper()
		expectError(t, e.post("sevslaptop", key, body), 429, "rate limit")
		if got := unified(key); got.status != 429 || !strings.Contains(string(got.body), "rate limit") {
			t.Fatalf("%s: unified call got %d %s, want 429 rate limit", when, got.status, got.body)
		}
	}
	admitted := func(key, when string) {
		t.Helper()
		expectError(t, e.post("sevslaptop", key, body), 503, "box offline")
		if got := unified(key); got.status == 429 {
			t.Fatalf("%s: unified call got 429 %s, want it admitted", when, got.body)
		}
	}

	if out, want := e.mustAdmin("rate-limit", "--key", "key_busy", "200", "4000", "--for", "1h"),
		"key key_busy: 200/min and 4000/day until 2026-12-16T19:00:00Z\n"; out != want {
		t.Fatalf("rate-limit --key printed %q, want %q", out, want)
	}
	e.mustAdmin("rate-limit", "--key", "key_slow", "2", "3", "--for", "10m")
	fc.Advance(2 * time.Second)

	box("ctk_busy", DefaultPerMinute)
	admitted("ctk_busy", "the 121st and 122nd calls of a key with 200 a minute")
	box("ctk_other", DefaultPerMinute)
	refused("ctk_other", "the 121st call of a key at the gateway-wide 120 a minute")
	box("ctk_slow", 2)
	refused("ctk_slow", "the third call of a key with 2 a minute")

	type limits struct {
		PerMinute int `json:"rate_per_minute"`
		PerDay    int `json:"rate_per_day"`
	}
	var site limits
	e.do("GET", "/api/site", nil).want(t, 200).decode(t, &site)
	if site != (limits{DefaultPerMinute, DefaultPerDay}) {
		t.Errorf("/api/site with keys' own limits gave %+v, want the gateway-wide %d and %d", site, DefaultPerMinute, DefaultPerDay)
	}

	// --clear ends key_slow's own limit, and the next minute it gets the gateway-wide 120.
	if out, want := e.mustAdmin("rate-limit", "--key", "key_slow", "--clear"),
		"key key_slow: its own rate limit cleared; 120/min and 2000/day per key apply\n"; out != want {
		t.Errorf("rate-limit --key --clear printed %q, want %q", out, want)
	}
	if out, want := e.mustAdmin("rate-limit", "--key", "key_slow", "--clear"),
		"key key_slow has no rate limit of its own\n"; out != want {
		t.Errorf("a second --clear printed %q, want %q", out, want)
	}
	fc.Advance(61 * time.Second)
	box("ctk_slow", 3)

	// After the end time, key_busy's 121st call in a minute is refused.
	fc.set(t0.Add(time.Hour))
	box("ctk_busy", DefaultPerMinute)
	refused("ctk_busy", "the 121st call after the key's own limit ended")
	if v, err := e.st.KeyRateLimits(t.Context(), fc.Now()); err != nil || len(v) != 0 {
		t.Errorf("limits in force after the end time: %+v %v, want none", v, err)
	}
}

// TestAdminRateLimitShow: admin rate-limit --show prints the stored gateway-wide pair, the pair in
// force and each key's own limit with its end time, and changes no row. A limit past its end time
// is left out.
func TestAdminRateLimitShow(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	fc := clockAt(t0)
	e := newGatewayEnv(t, fc)
	if !strings.Contains(AdminUsage, "\n  rate-limit --show ") {
		t.Errorf("AdminUsage lacks rate-limit --show:\n%s", AdminUsage)
	}
	for _, k := range []store.Key{
		{ID: "key_a", Label: "aaaaaa", Hash: hashSecret("ctk_aaaaaa"), CreatedAt: t0},
		{ID: "key_b", Label: "bbbbbb", Hash: hashSecret("ctk_bbbbbb"), CreatedAt: t0},
		{ID: "key_c", Label: "cccccc", Hash: hashSecret("ctk_cccccc"), CreatedAt: t0},
	} {
		if err := e.st.InsertKey(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	dump := func() string { return (&toolEnv{gwEnv: e}).dumpTables() }

	before := dump()
	want := "stored     none\nin force   120/min and 2000/day per key\nno key has a rate limit of its own\n"
	if out := e.mustAdmin("rate-limit", "--show"); out != want {
		t.Errorf("rate-limit --show on a fresh database printed:\n%s\nwant:\n%s", out, want)
	}
	if after := dump(); after != before {
		t.Errorf("rate-limit --show changed the database")
	}

	e.mustAdmin("rate-limit", "600", "10000")
	e.mustAdmin("rate-limit", "--key", "bbbbbb", "50", "500", "--for", "7d")
	e.mustAdmin("rate-limit", "--key", "key_a", "1000", "20000", "--for", "90m")
	e.mustAdmin("rate-limit", "--key", "key_c", "10", "100", "--for", "1m")
	fc.Advance(time.Minute) // key_c's limit ends
	before = dump()
	want = `stored     600/min and 10000/day per key
in force   600/min and 10000/day per key
KEY LABEL  KEY ID                PER_MIN  PER_DAY  UNTIL
aaaaaa     key_a                    1000    20000  2026-12-16T19:30:00Z
bbbbbb     key_b                      50      500  2026-12-23T18:00:00Z
`
	if out := e.mustAdmin("rate-limit", "--show"); out != want {
		t.Errorf("rate-limit --show printed:\n%s\nwant:\n%s", out, want)
	}
	if after := dump(); after != before {
		t.Errorf("rate-limit --show changed the database:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestAdminRateLimitKeyRefusals: admin rate-limit --key refuses an unknown key, a label that
// several keys share, figures out of range, a missing, malformed or too long --for, and any other
// form, each with its reason, and changes no row.
func TestAdminRateLimitKeyRefusals(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	now := time.Now().UTC()
	for _, k := range []store.Key{
		{ID: "key_a", Label: "aaaaaa", Hash: hashSecret("ctk_aaaaaa"), CreatedAt: now},
		{ID: "key_dup_one", Label: "dup999", Hash: hashSecret("ctk_dup999one"), CreatedAt: now},
		{ID: "key_dup_two", Label: "dup999", Hash: hashSecret("ctk_dup999two"), CreatedAt: now},
	} {
		if err := e.st.InsertKey(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	e.mustAdmin("rate-limit", "--key", "key_a", "300", "3000", "--for", "1h")
	before := (&toolEnv{gwEnv: e}).dumpTables()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--key", "nosuch", "200", "4000", "--for", "1h"}, "no key with id or label nosuch"},
		{[]string{"--key", "nosuch", "--clear"}, "no key with id or label nosuch"},
		{[]string{"--key", "dup999", "200", "4000", "--for", "1h"}, "label dup999 matches 2 keys (key_dup_one, key_dup_two); give the key id"},
		{[]string{"--key", "key_a", "200", "4000"}, "--for DURATION"},
		{[]string{"--key", "key_a", "200", "4000", "--for"}, "--for DURATION"},
		{[]string{"--key", "key_a", "200", "4000", "--for", "soon"}, "a duration such as 90m, 12h or 7d"},
		{[]string{"--key", "key_a", "200", "4000", "--for", "-1h"}, "from 1m to 30d"},
		{[]string{"--key", "key_a", "200", "4000", "--for", "30s"}, "from 1m to 30d"},
		{[]string{"--key", "key_a", "200", "4000", "--for", "31d"}, "from 1m to 30d"},
		{[]string{"--key", "key_a", "0", "4000", "--for", "1h"}, "PER_MIN (1 to 10000) and PER_DAY (PER_MIN to 1000000)"},
		{[]string{"--key", "key_a", "200", "100", "--for", "1h"}, "PER_MIN (1 to 10000) and PER_DAY (PER_MIN to 1000000)"},
		{[]string{"--key", "key_a", "10001", "20000", "--for", "1h"}, "PER_MIN (1 to 10000) and PER_DAY (PER_MIN to 1000000)"},
		{[]string{"--key", "key_a", "lots", "4000", "--for", "1h"}, "PER_MIN (1 to 10000) and PER_DAY (PER_MIN to 1000000)"},
		{[]string{"--key", "key_a", "200", "4000", "--for", "1h", "extra"}, "rate-limit takes"},
		{[]string{"--key", "key_a"}, "rate-limit takes"},
		{[]string{"--key"}, "rate-limit takes"},
		{[]string{"--show", "key_a"}, "rate-limit takes"},
		{[]string{"200", "4000", "--for", "1h"}, "rate-limit takes"},
		{[]string{"--clear", "--key", "key_a"}, "rate-limit takes"},
	} {
		out, err := e.admin(append([]string{"rate-limit"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out != "" {
			t.Errorf("rate-limit %q: %v, printed %q; want a refusal saying %q", tc.args, err, out, tc.want)
		}
	}
	if after := (&toolEnv{gwEnv: e}).dumpTables(); after != before {
		t.Errorf("a refused rate-limit changed the database:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
