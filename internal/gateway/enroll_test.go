package gateway

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

type startJSON struct {
	Code          string    `json:"code"`
	BrowserSecret string    `json:"browser_secret"`
	ExpiresAt     time.Time `json:"expires_at"`
	Command       string    `json:"command"`
	Box           string    `json:"box"`
	Taken         bool      `json:"taken"`
	Proved        bool      `json:"proved"`
}

type statusJSON struct {
	State   string `json:"state"`
	Machine *struct {
		Hostname string `json:"hostname"`
		Hardware struct {
			Chip     string `json:"chip"`
			MemoryGB int    `json:"memory_gb"`
		} `json:"hardware"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	} `json:"machine"`
}

type confirmJSON struct {
	Box          string `json:"box"`
	OwnerKey     string `json:"owner_key"`
	OwnerKeyKept bool   `json:"owner_key_kept"`
	Message      string `json:"message"`
	Address      string `json:"address"`
}

type tokenJSON struct {
	Box   string `json:"box"`
	Token string `json:"token"`
}

// invite makes an invite as the admin CLI does and returns it.
func (e *gwEnv) invite() string {
	e.t.Helper()
	inv := strings.TrimSpace(e.mustAdmin("invite", "for a test"))
	if inv == "" || strings.Contains(inv, " ") {
		e.t.Fatalf("invite output %q", inv)
	}
	return inv
}

func (e *gwEnv) start(invite, box, display string) apiResp {
	e.t.Helper()
	return e.startWith(invite, box, display, "")
}

// startWith starts an enrollment, presenting ownerKey as proof of a taken name when it is set.
func (e *gwEnv) startWith(invite, box, display, ownerKey string) apiResp {
	e.t.Helper()
	body := map[string]string{"invite": invite, "box": box, "display_name": display}
	if ownerKey != "" {
		body["owner_key"] = ownerKey
	}
	return e.do("POST", "/api/enroll/start", body)
}

func (e *gwEnv) redeem(code string, card *proto.Card) apiResp {
	e.t.Helper()
	return e.redeemWith(code, card, "")
}

// redeemWith redeems a code, presenting boxToken as proof of a taken name when it is set.
func (e *gwEnv) redeemWith(code string, card *proto.Card, boxToken string) apiResp {
	e.t.Helper()
	body := map[string]any{"code": code, "card": card}
	if boxToken != "" {
		body["box_token"] = boxToken
	}
	r := e.do("POST", "/api/enroll/redeem", body)
	if r.status == 200 {
		var rd struct {
			ConfirmCode string `json:"confirm_code"`
		}
		r.decode(e.t, &rd)
		e.confirmCodes[code] = rd.ConfirmCode
	}
	return r
}

// proof is what a re-enrollment of a taken name presents: the box's owner key at start, or the
// agent's box token at redeem. The zero value presents nothing.
type proof struct{ ownerKey, boxToken string }

// status polls as the page does: the enrollment code in X-Enroll-Code, never in the URL.
func (e *gwEnv) status(code, browser string) apiResp {
	e.t.Helper()
	return e.do("GET", "/api/enroll/status", nil, "X-Enroll-Code", code, "X-Browser-Secret", browser)
}

// confirm presses Confirm with the confirmation code the agent got at redeem.
func (e *gwEnv) confirm(code, browser string) apiResp {
	e.t.Helper()
	return e.confirmWith(code, browser, e.confirmCodes[code])
}

// confirmWith presses Confirm with confirmCode as typed.
func (e *gwEnv) confirmWith(code, browser, confirmCode string) apiResp {
	e.t.Helper()
	return e.do("POST", "/api/enroll/confirm", map[string]string{"code": code, "confirm_code": confirmCode},
		"X-Browser-Secret", browser)
}

// token polls as the agent does: the enrollment code in X-Enroll-Code, never in the URL.
func (e *gwEnv) token(code, redeem string) apiResp {
	e.t.Helper()
	return e.do("GET", "/api/enroll/token", nil, "X-Enroll-Code", code, "X-Redeem-Secret", redeem)
}

type enrolled struct {
	invite, code, browser, redeem, ownerKey, token string
	started                                        startJSON
	confirmed                                      confirmJSON
}

// begin starts and redeems an enrollment for box with card.
func (e *gwEnv) begin(box string, card proto.Card, display string) enrolled {
	e.t.Helper()
	return e.beginWith(box, card, display, proof{})
}

// beginWith is begin with a proof of possession for a taken name.
func (e *gwEnv) beginWith(box string, card proto.Card, display string, p proof) enrolled {
	e.t.Helper()
	var en enrolled
	en.invite = e.invite()
	e.startWith(en.invite, box, display, p.ownerKey).want(e.t, 200).decode(e.t, &en.started)
	en.code, en.browser = en.started.Code, en.started.BrowserSecret
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeemWith(en.code, &card, p.boxToken).want(e.t, 200).decode(e.t, &rd)
	en.redeem = rd.RedeemSecret
	return en
}

// enroll runs the whole enrollment for box with card: start, redeem, confirm, token.
func (e *gwEnv) enroll(box string, card proto.Card, display string) enrolled {
	e.t.Helper()
	return e.enrollWith(box, card, display, proof{})
}

// enrollWith is enroll with a proof of possession for a taken name. On a re-enrollment Confirm
// returns no owner key, so en.ownerKey stays empty and en.confirmed says the key was kept.
func (e *gwEnv) enrollWith(box string, card proto.Card, display string, p proof) enrolled {
	e.t.Helper()
	en := e.beginWith(box, card, display, p)
	var c confirmJSON
	e.confirm(en.code, en.browser).want(e.t, 200).decode(e.t, &c)
	en.ownerKey, en.confirmed = c.OwnerKey, c
	var tk tokenJSON
	e.token(en.code, en.redeem).want(e.t, 200).decode(e.t, &tk)
	if tk.Box != box || tk.Token == "" {
		e.t.Fatalf("token %+v", tk)
	}
	en.token = tk.Token
	return en
}

func TestEnrollHappyPath(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	inv := e.invite()
	before := time.Now()
	var st startJSON
	e.start(inv, "sevslaptop", "Sev's laptop").want(t, 200).decode(t, &st)
	if len(st.Code) != 52 || !strings.HasPrefix(st.BrowserSecret, "cts_") || st.Box != "sevslaptop" || st.Taken {
		t.Fatalf("start %+v", st)
	}
	if st.Command != "curl -fsSL https://communitytokens.org/install.sh | sh -s -- "+st.Code {
		t.Fatalf("command %q", st.Command)
	}
	if d := st.ExpiresAt.Sub(before); d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("expires in %v", d)
	}

	var s statusJSON
	e.status(st.Code, st.BrowserSecret).want(t, 200).decode(t, &s)
	if s.State != "waiting" || s.Machine != nil {
		t.Fatalf("status before redeem %+v", s)
	}

	card := testCard("sevs-mbp")
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeem(st.Code, &card).want(t, 200).decode(t, &rd)
	if !strings.HasPrefix(rd.RedeemSecret, "cts_") {
		t.Fatalf("redeem %+v", rd)
	}
	s = statusJSON{}
	e.status(st.Code, st.BrowserSecret).want(t, 200).decode(t, &s)
	if s.State != "redeemed" || s.Machine == nil || s.Machine.Hostname != "sevs-mbp" ||
		s.Machine.Hardware.Chip != "Apple M4 Max" || s.Machine.Hardware.MemoryGB != 48 ||
		len(s.Machine.Models) != 1 || s.Machine.Models[0].Name != "qwen4:35b-a3b" {
		t.Fatalf("status after redeem %+v", s)
	}
	e.token(st.Code, rd.RedeemSecret).want(t, 202) // until Confirm

	var c confirmJSON
	e.confirm(st.Code, st.BrowserSecret).want(t, 200).decode(t, &c)
	if c.Box != "sevslaptop" || !keyRE.MatchString(c.OwnerKey) || c.Address != "https://sevslaptop.communitytokens.org" {
		t.Fatalf("confirm %+v", c)
	}
	// Ruling 12: the owner key is issued at Confirm, for this box.
	k, err := e.st.KeyByHash(e.t.Context(), hashSecret(c.OwnerKey))
	if err != nil || k.OwnerBox != "sevslaptop" || k.Label != c.OwnerKey[4:10] || k.Disabled {
		t.Fatalf("owner key %+v %v", k, err)
	}
	b, err := e.st.GetBox(t.Context(), "sevslaptop")
	if err != nil || b.OwnerKeyID != k.ID || b.MachineID != machineID(card) || b.DisplayName != "Sev's laptop" || b.TokenHash != "" {
		t.Fatalf("box %+v %v", b, err)
	}
	s = statusJSON{}
	e.status(st.Code, st.BrowserSecret).want(t, 200).decode(t, &s)
	if s.State != "confirmed" {
		t.Fatalf("status after confirm %+v", s)
	}

	var tk tokenJSON
	e.token(st.Code, rd.RedeemSecret).want(t, 200).decode(t, &tk)
	if tk.Box != "sevslaptop" || !strings.HasPrefix(tk.Token, "ctt_") {
		t.Fatalf("token %+v", tk)
	}
	if b, _ := e.st.GetBox(t.Context(), "sevslaptop"); b.TokenHash != hashSecret(tk.Token) {
		t.Fatal("box token hash not stored")
	}
	e.token(st.Code, rd.RedeemSecret).wantError(t, 410, "already collected")
	e.connectCard("sevslaptop", tk.Token, true, &card) // the box goes live with its token

	in, err := e.st.GetInvite(t.Context(), hashSecret(inv))
	if err != nil || in.UsedAt == nil {
		t.Fatalf("invite %+v %v", in, err)
	}
	e.start(inv, "another", "").wantError(t, 403, "invite already used")

	// Only hashes are stored: no secret appears anywhere in the database files.
	var dbBytes []byte
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(filepath.Clean(e.dbPath + suffix))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		dbBytes = append(dbBytes, b...)
	}
	for name, secret := range map[string]string{"invite": inv, "code": st.Code, "browser secret": st.BrowserSecret,
		"redeem secret": rd.RedeemSecret, "owner key": c.OwnerKey, "box token": tk.Token,
		"confirmation code": e.confirmCodes[st.Code]} {
		if bytes.Contains(dbBytes, []byte(secret)) || bytes.Contains(dbBytes, []byte(strings.ToUpper(secret))) {
			t.Errorf("%s stored in plain text", name)
		}
	}
}

func TestEnrollNeedsBrowserSecret(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	en := e.begin("sevslaptop", testCard("sevs-mbp"), "")
	e.do("POST", "/api/enroll/confirm", map[string]string{"code": en.code}).wantError(t, 403, "browser secret")
	e.confirm(en.code, "wrong").wantError(t, 403, "browser secret")
	e.confirm(en.code, en.redeem).wantError(t, 403, "browser secret") // the agent's secret is not the browser's
	e.do("GET", "/api/enroll/status", nil, "X-Enroll-Code", en.code).wantError(t, 403, "browser secret")
	e.status(en.code, en.redeem).wantError(t, 403, "browser secret")
	if b, err := e.st.GetBox(t.Context(), "sevslaptop"); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("box created without Confirm: %+v %v", b, err)
	}
	e.token(en.code, en.redeem).want(t, 202)
	e.confirm(en.code, en.browser).want(t, 200)
}

var confirmCodeRE = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{6}$`) // Crockford base32: no I, L, O, U

// otherCode is a well-formed confirmation code that is not c.
func otherCode(c string) string {
	if c[0] == '7' {
		return "8" + c[1:]
	}
	return "7" + c[1:]
}

// TestConfirmNeedsCode: Confirm needs the code the agent printed after its redeem. A stranger who
// reads the enrollment code off a projector and redeems it first with a copy of the producer's
// card holds that code; the producer does not, so the producer's Confirm cannot go live for the
// stranger's agent.
func TestConfirmNeedsCode(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	var st startJSON
	e.start(e.invite(), "sevslaptop", "").want(t, 200).decode(t, &st)
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
		ConfirmCode  string `json:"confirm_code"`
	}
	e.redeem(st.Code, &card).want(t, 200).decode(t, &rd)
	if !confirmCodeRE.MatchString(rd.ConfirmCode) {
		t.Fatalf("confirmation code %q", rd.ConfirmCode)
	}
	if s := e.status(st.Code, st.BrowserSecret).want(t, 200); bytes.Contains(s.body, []byte(rd.ConfirmCode)) {
		t.Fatal("the page's status shows the confirmation code")
	}

	// A missing code is refused and does not count toward the five tries.
	for i := 0; i < 6; i++ {
		e.do("POST", "/api/enroll/confirm", map[string]string{"code": st.Code}, "X-Browser-Secret", st.BrowserSecret).
			wantError(t, 403, "confirmation code")
		e.confirmWith(st.Code, st.BrowserSecret, " - ").wantError(t, 403, "confirmation code")
	}
	e.confirmWith(st.Code, st.BrowserSecret, otherCode(rd.ConfirmCode)).wantError(t, 403, "confirmation code does not match")
	e.confirmWith(st.Code, "wrong", rd.ConfirmCode).wantError(t, 403, "browser secret") // the code alone is not enough
	if _, err := e.st.GetBox(t.Context(), "sevslaptop"); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("box created without the right code: %v", err)
	}
	// Typed by hand from the terminal's XXX-XXX: lowercase, a hyphen, spaces around it.
	typed := " " + strings.ToLower(rd.ConfirmCode[:3]) + "-" + strings.ToLower(rd.ConfirmCode[3:]) + " "
	var c confirmJSON
	e.confirmWith(st.Code, st.BrowserSecret, typed).want(t, 200).decode(t, &c)
	if c.Box != "sevslaptop" || c.OwnerKey == "" {
		t.Fatalf("confirm %+v", c)
	}
	e.token(st.Code, rd.RedeemSecret).want(t, 200)

	// Five wrong codes expire the enrollment; after that even the right code gets 410.
	en := e.begin("box-two", testCard("host-two"), "")
	right := e.confirmCodes[en.code]
	for i := 1; i <= 5; i++ {
		e.confirmWith(en.code, en.browser, otherCode(right)).wantError(t, 403, "confirmation code does not match")
		var s statusJSON
		e.status(en.code, en.browser).want(t, 200).decode(t, &s)
		if want := map[bool]string{true: "expired", false: "redeemed"}[i == 5]; s.State != want {
			t.Fatalf("after %d wrong codes: state %q, want %q", i, s.State, want)
		}
	}
	e.confirmWith(en.code, en.browser, right).wantError(t, 410, "expired")
	e.token(en.code, en.redeem).wantError(t, 410, "expired")
	if _, err := e.st.GetBox(t.Context(), "box-two"); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("box created after five wrong codes: %v", err)
	}

	// Four wrong codes leave the fifth try to the right code.
	en = e.begin("box-three", testCard("host-three"), "")
	right = e.confirmCodes[en.code]
	for i := 0; i < 4; i++ {
		e.confirmWith(en.code, en.browser, otherCode(right)).wantError(t, 403, "does not match")
	}
	e.confirmWith(en.code, en.browser, right).want(t, 200)
}

// TestConfirmCodeForm: codes use the Crockford alphabet, and Confirm reads them as Crockford does.
func TestConfirmCodeForm(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		c := newConfirmCode()
		if !confirmCodeRE.MatchString(c) {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 1990 {
		t.Fatalf("%d distinct codes in 2000", len(seen))
	}
	// Case, hyphens and spaces are ignored; O reads as 0, I and L as 1.
	for in, want := range map[string]string{"AB0-1CD": "AB01CD", " ab0 1cd ": "AB01CD", "abo-icd": "AB01CD",
		"ABO-LCD": "AB01CD", "--": "", "": ""} {
		if got := normConfirm(in); got != want {
			t.Errorf("normConfirm(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnrollExpires(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("sevs-mbp")

	var st startJSON
	e.start(e.invite(), "sevslaptop", "").want(t, 200).decode(t, &st)
	if !st.ExpiresAt.Equal(fc.Now().Add(10 * time.Minute)) {
		t.Fatalf("expires %v", st.ExpiresAt)
	}
	fc.Advance(10 * time.Minute)
	e.redeem(st.Code, &card).wantError(t, 410, "expired")
	var s statusJSON
	e.status(st.Code, st.BrowserSecret).want(t, 200).decode(t, &s)
	if s.State != "expired" {
		t.Fatalf("status %+v", s)
	}

	// Redeemed but not confirmed in time.
	en := e.begin("sevslaptop", card, "")
	fc.Advance(10 * time.Minute)
	e.confirm(en.code, en.browser).wantError(t, 410, "expired")
	e.token(en.code, en.redeem).wantError(t, 410, "expired")

	// Confirmed just in time: the agent has another 10 minutes to collect its token.
	en = e.begin("just-in-time", card, "")
	fc.Advance(9 * time.Minute)
	e.confirm(en.code, en.browser).want(t, 200)
	fc.Advance(9 * time.Minute)
	e.token(en.code, en.redeem).want(t, 200)

	// Confirmed, token never collected within the window.
	en = e.begin("never-collected", card, "")
	e.confirm(en.code, en.browser).want(t, 200)
	fc.Advance(10 * time.Minute)
	e.token(en.code, en.redeem).wantError(t, 410, "expired")
}

func TestEnrollStates(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	inv := e.invite()
	var st startJSON
	e.start(inv, "sevslaptop", "").want(t, 200).decode(t, &st)

	e.token(st.Code, "anything").wantError(t, 403, "redeem secret") // nothing redeemed yet
	e.confirm(st.Code, st.BrowserSecret).wantError(t, 409, "waiting")
	e.redeem(st.Code, nil).wantError(t, 400, "card")
	noHost := card
	noHost.Hostname = ""
	e.redeem(st.Code, &noHost).wantError(t, 400, "hostname")

	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeem(st.Code, &card).want(t, 200).decode(t, &rd)
	e.redeem(st.Code, &card).wantError(t, 409, "already used")
	e.token(st.Code, st.BrowserSecret).wantError(t, 403, "redeem secret")
	e.token(st.Code, rd.RedeemSecret).want(t, 202)
	var c confirmJSON
	e.confirm(st.Code, st.BrowserSecret).want(t, 200).decode(t, &c)
	r := e.confirm(st.Code, st.BrowserSecret)
	r.wantError(t, 409, "already confirmed")
	if bytes.Contains(r.body, []byte("ctk_")) {
		t.Fatal("owner key returned twice")
	}
	e.token(st.Code, rd.RedeemSecret).want(t, 200)
	e.token(st.Code, rd.RedeemSecret).wantError(t, 410, "already collected")

	for _, r := range []apiResp{e.redeem("nope", &card), e.status("nope", "x"), e.confirm("nope", "x"), e.token("nope", "x")} {
		r.wantError(t, 404, "unknown enrollment code")
	}

	e.start("not-an-invite", "abc", "").wantError(t, 403, "invalid invite")
	e.start("", "abc", "").wantError(t, 403, "invalid invite")
	e.do("POST", "/api/enroll/start", "not an object").want(t, 400)

	// One invite, two enrollments: the first Confirm uses it.
	inv = e.invite()
	var a, b startJSON
	e.start(inv, "box-a", "").want(t, 200).decode(t, &a)
	e.start(strings.ToUpper(" "+inv+" "), "box-b", "").want(t, 200).decode(t, &b) // typed by hand
	e.redeem(a.Code, &card).want(t, 200)
	other := testCard("other-host")
	e.redeem(b.Code, &other).want(t, 200)
	e.confirm(a.Code, a.BrowserSecret).want(t, 200)
	e.confirm(b.Code, b.BrowserSecret).wantError(t, 409, "invite already used")
	if _, err := e.st.GetBox(t.Context(), "box-b"); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("box-b created: %v", err)
	}
}

func TestBoxNameRules(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	for name, rule := range map[string]string{
		"ab":                    "3 to 32 characters",
		strings.Repeat("a", 33): "3 to 32 characters",
		"Sev":                   "lowercase letters, digits and hyphens",
		"a--":                   "start and end with a letter or digit",
		"-ab":                   "start and end with a letter or digit",
		"sev laptop":            "lowercase letters, digits and hyphens",
		"www":                   "reserved",
		"api":                   "reserved",
		"admin":                 "reserved",
		"mail":                  "reserved",
		"dl":                    "3 to 32 characters",
		"agent":                 "reserved",
		"status":                "reserved",
		"vancouver":             "reserved",
		"frankfurt":             "reserved",
		"singapore":             "reserved",
	} {
		r := e.start(e.invite(), name, "")
		if r.status != 400 {
			t.Errorf("%q: %d %s", name, r.status, r.body)
			continue
		}
		if msg := errMessage(t, string(r.body)); !strings.Contains(msg, rule) {
			t.Errorf("%q: message %q does not name the rule %q", name, msg, rule)
		}
	}
	for _, name := range []string{"abc", "a-b", "sevslaptop", "test-e2e", strings.Repeat("a", 32), "4090-rig"} {
		e.start(e.invite(), name, "").want(t, 200)
	}

	// A taken name: start says so; another machine cannot redeem or confirm it.
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	var st startJSON
	e.start(e.invite(), "sevslaptop", "").want(t, 200).decode(t, &st)
	if !st.Taken {
		t.Fatalf("start on a taken name %+v", st)
	}
	stranger := testCard("strangers-pc")
	e.redeem(st.Code, &stranger).wantError(t, 409, "box name is taken")
	var s statusJSON
	e.status(st.Code, st.BrowserSecret).want(t, 200).decode(t, &s)
	if s.State != "waiting" { // a stranger's redeem does not spend the producer's code
		t.Fatalf("status %+v", s)
	}

	// Two new enrollments race for one free name: the second Confirm finds it taken.
	a := e.begin("free-name", testCard("host-a"), "")
	b := e.begin("free-name", testCard("host-b"), "")
	e.confirm(a.code, a.browser).want(t, 200)
	e.confirm(b.code, b.browser).wantError(t, 409, "box name is taken")
}

// TestMachineID: the machine id is informational (possession decides re-enrollment). It hashes
// chip, memory and OS family, so a hostname change or an OS update keeps it.
func TestMachineID(t *testing.T) {
	t.Parallel()
	base := testCard("sevs-mbp")
	id := machineID(base)
	if len(id) != 64 {
		t.Fatalf("id %q", id)
	}
	same := []func(*proto.Card){
		func(c *proto.Card) { c.Hostname = "renamed-mbp" },
		func(c *proto.Card) { c.Hardware.OS = "macOS 26.2" },
		func(c *proto.Card) { c.Hardware.GPU = "other" },
		func(c *proto.Card) { c.Hardware.GPUCores = 32 },
		func(c *proto.Card) { c.Hardware.Arch = "amd64" },
		func(c *proto.Card) { c.Models = append(c.Models, proto.Model{Name: "qwen2.5:0.5b"}) },
		func(c *proto.Card) { c.AgentVersion = "0.2.0" },
		func(c *proto.Card) { c.Engine = proto.EngineInfo{Name: "lmstudio", Version: "1.2.6"} },
	}
	for i, f := range same {
		c := testCard("sevs-mbp")
		f(&c)
		if machineID(c) != id {
			t.Errorf("change %d changed the machine id", i)
		}
	}
	differ := []func(*proto.Card){
		func(c *proto.Card) { c.Hardware.Chip = "Apple M4 Pro" },
		func(c *proto.Card) { c.Hardware.MemoryGB = 64 },
		func(c *proto.Card) { c.Hardware.OS = "Ubuntu 24.04.1 LTS" },
	}
	for i, f := range differ {
		c := testCard("sevs-mbp")
		f(&c)
		if machineID(c) == id {
			t.Errorf("change %d kept the machine id", i)
		}
	}
	a, b := testCard("x"), testCard("x")
	a.Hardware.OS, b.Hardware.OS = "Ubuntu 24.04.1 LTS", "Ubuntu 24.04.2 LTS"
	if machineID(a) != machineID(b) {
		t.Error("a Linux point release changed the machine id")
	}
}

// chat sends one chat as key to box's agent a, answers it, and returns the status.
func (e *gwEnv) chat(box, key string, a *fakeAgent) int {
	e.t.Helper()
	res := e.postAsync(box, key, chatBody("qwen4:35b-a3b", "q", true))
	a.answer(a.nextReq().ID, "ok")
	return recv(e.t, res).status
}

// TestReenrollWithBoxToken: the agent's current box token, presented at redeem, re-enrolls the
// name. The box keeps its owner key unchanged and its totals, even after an OS update.
func TestReenrollWithBoxToken(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	first := e.enroll("sevslaptop", card, "Sev's laptop")
	old := e.connectCard("sevslaptop", first.token, true, &card)
	box0, _ := e.st.GetBox(t.Context(), "sevslaptop")
	owner0, _ := e.st.KeyByHash(e.t.Context(), hashSecret(first.ownerKey))
	e.insertUsage("sevslaptop", owner0.ID, 200, intp(10), intp(20))
	e.insertUsage("sevslaptop", "k-consumer", 200, intp(1), intp(2))

	// macOS updated since the first enrollment, and the producer shares another model.
	again := testCard("sevs-mbp")
	again.Hardware.OS = "macOS 26.2"
	again.Models = append(again.Models, proto.Model{Name: "qwen2.5:0.5b"})
	again.AgentVersion = "0.1.1"
	second := e.enrollWith("sevslaptop", again, "", proof{boxToken: first.token})
	if !second.started.Taken {
		t.Fatal("start did not say the name is taken")
	}
	if c := second.confirmed; c.OwnerKey != "" || !c.OwnerKeyKept || !strings.Contains(c.Message, "still works") {
		t.Fatalf("confirm on re-enrollment %+v", c)
	}
	select { // Confirm voids the old token, so its connection ends now
	case <-old.done:
	case <-time.After(5 * time.Second):
		t.Fatal("old connection kept")
	}
	box1, err := e.st.GetBox(t.Context(), "sevslaptop")
	if err != nil || !box1.CreatedAt.Equal(box0.CreatedAt) || box1.OwnerKeyID != box0.OwnerKeyID ||
		box1.DisplayName != "Sev's laptop" || !strings.Contains(box1.CardJSON, "qwen2.5:0.5b") ||
		box1.MachineID != machineID(again) || box1.TokenHash != hashSecret(second.token) {
		t.Fatalf("box %+v %v (was %+v)", box1, err, box0)
	}
	owner1, err := e.st.KeyByHash(e.t.Context(), hashSecret(first.ownerKey)) // the same secret still works
	if err != nil || owner1 != owner0 {
		t.Fatalf("owner key %+v %v (was %+v)", owner1, err, owner0)
	}
	var c cardJSON
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &c)
	if c.Usage.Requests != 2 || c.Usage.Tokens != 33 || len(c.Models) != 2 {
		t.Fatalf("card after re-enrolling %+v", c)
	}
	if second.token == first.token {
		t.Fatal("same box token issued again")
	}
	if _, status, err := e.dialAgent(first.token); err == nil || status != 401 {
		t.Fatalf("old token: status %d %v", status, err)
	}
	a := e.connectCard("sevslaptop", second.token, true, &again)
	if got := e.chat("sevslaptop", first.ownerKey, a); got != 200 {
		t.Fatalf("owner key after re-enrolling: %d", got)
	}
}

// TestReenrollWithOwnerKey: the box's owner key, presented by the browser at start, re-enrolls
// the name; the agent needs no token (a new machine, or a lost config).
func TestReenrollWithOwnerKey(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	first := e.enroll("sevslaptop", card, "Sev's laptop")
	box0, _ := e.st.GetBox(t.Context(), "sevslaptop")
	moved := testCard("sevs-new-mbp") // another computer altogether
	moved.Hardware.Chip, moved.Hardware.MemoryGB = "Apple M5 Max", 128
	second := e.enrollWith("sevslaptop", moved, "Sev's new laptop", proof{ownerKey: first.ownerKey})
	if !second.started.Taken || !second.started.Proved || !second.confirmed.OwnerKeyKept {
		t.Fatalf("start %+v confirm %+v", second.started, second.confirmed)
	}
	box1, _ := e.st.GetBox(t.Context(), "sevslaptop")
	if box1.OwnerKeyID != box0.OwnerKeyID || !box1.CreatedAt.Equal(box0.CreatedAt) || box1.DisplayName != "Sev's new laptop" ||
		box1.MachineID != machineID(moved) {
		t.Fatalf("box %+v (was %+v)", box1, box0)
	}
	if k, err := e.st.KeyByHash(e.t.Context(), hashSecret(first.ownerKey)); err != nil || k.ID != box0.OwnerKeyID {
		t.Fatalf("owner key %+v %v", k, err)
	}
	a := e.connectCard("sevslaptop", second.token, true, &moved)
	if got := e.chat("sevslaptop", first.ownerKey, a); got != 200 {
		t.Fatalf("owner key after re-enrolling: %d", got)
	}
}

// TestReenrollNeedsPossession: the same reported hostname, chip, memory and OS prove nothing; a
// wrong box token or owner key proves nothing either. Sev's agent stays connected and served.
func TestReenrollNeedsPossession(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	sev := e.enroll("sevslaptop", card, "Sev's laptop")
	a := e.connectCard("sevslaptop", sev.token, true, &card)
	other := e.enroll("other-box", testCard("other-host"), "")
	var consumer keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200).decode(t, &consumer)
	const rule = "ct-gateway admin release-name"

	inv := e.invite()
	var st startJSON
	e.start(inv, "sevslaptop", "").want(t, 200).decode(t, &st)
	if !st.Taken || st.Proved {
		t.Fatalf("start %+v", st)
	}
	same := testCard("sevs-mbp") // every value the status page and the public card show
	e.redeem(st.Code, &same).wantError(t, 409, rule)
	for _, tok := range []string{"ctt_" + strings.Repeat("a", 52), other.token, consumer.Key, sev.ownerKey} {
		e.redeemWith(st.Code, &same, tok).wantError(t, 409, rule)
	}
	for _, key := range []string{"ctk_" + strings.Repeat("a", 32), other.ownerKey, consumer.Key, sev.token} {
		e.startWith(inv, "sevslaptop", "", key).wantError(t, 409, rule)
	}
	var s statusJSON
	e.status(st.Code, st.BrowserSecret).want(t, 200).decode(t, &s)
	if s.State != "waiting" {
		t.Fatalf("status %+v", s)
	}
	e.confirm(st.Code, st.BrowserSecret).wantError(t, 409, "waiting")

	select {
	case <-a.done:
		t.Fatal("Sev's agent was disconnected")
	case <-time.After(50 * time.Millisecond):
	}
	if !e.hub.Online("sevslaptop") {
		t.Fatal("Sev's box went offline")
	}
	if b, _ := e.st.GetBox(t.Context(), "sevslaptop"); b.TokenHash != hashSecret(sev.token) {
		t.Fatal("Sev's box token changed")
	}
	if got := e.chat("sevslaptop", sev.ownerKey, a); got != 200 {
		t.Fatalf("Sev's owner key: %d", got)
	}
	if got := e.chat("sevslaptop", consumer.Key, a); got != 200 {
		t.Fatalf("a consumer on Sev's box: %d", got)
	}

	// A disabled owner key proves nothing.
	e.mustAdmin("disable-key", sev.confirmedKeyID(e))
	e.startWith(e.invite(), "sevslaptop", "", sev.ownerKey).wantError(t, 409, rule)
}

func (en enrolled) confirmedKeyID(e *gwEnv) string {
	e.t.Helper()
	k, err := e.st.KeyByHash(e.t.Context(), hashSecret(en.ownerKey))
	if err != nil {
		e.t.Fatal(err)
	}
	return k.ID
}

// TestProofBoundToBox: a proof is for the box it was shown against. If the name is released and
// enrolled by someone else before Confirm, the old proof confirms nothing: release-name expired
// the enrollment, and even an enrollment left open (as release-name left them before) gets 409.
func TestProofBoundToBox(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	sev := e.enroll("sevslaptop", card, "")
	pending := e.beginWith("sevslaptop", card, "", proof{boxToken: sev.token})
	e.mustAdmin("release-name", "sevslaptop")
	next := e.enroll("sevslaptop", testCard("someone-else"), "")
	e.confirm(pending.code, pending.browser).wantError(t, 410, "expired")
	e.exec(`UPDATE enrollments SET state='redeemed' WHERE code=?`, hashSecret(pending.code))
	e.confirm(pending.code, pending.browser).wantError(t, 409, "box name is taken")
	if b, _ := e.st.GetBox(t.Context(), "sevslaptop"); b.TokenHash != hashSecret(next.token) {
		t.Fatal("the old proof changed the new box")
	}
}

// TestReleaseName: release-name deletes the box and its token and keeps its usage rows (ruling 10).
func TestReleaseName(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	a := e.connectCard("sevslaptop", en.token, true, &card)
	owner, _ := e.st.KeyByHash(e.t.Context(), hashSecret(en.ownerKey))
	e.insertUsage("sevslaptop", owner.ID, 200, intp(10), intp(20))
	e.insertUsage("sevslaptop", "k-consumer", 200, nil, nil)

	e.mustAdmin("release-name", "sevslaptop")
	if _, err := e.st.GetBox(t.Context(), "sevslaptop"); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("box kept: %v", err)
	}
	if _, err := e.st.BoxByTokenHash(t.Context(), hashSecret(en.token)); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("token kept: %v", err)
	}
	if rows, _ := e.st.ListUsage(t.Context(), "sevslaptop"); len(rows) != 2 {
		t.Fatalf("usage rows %d", len(rows))
	}
	if k, _ := e.st.GetKey(t.Context(), owner.ID); k.OwnerBox != "" {
		t.Fatalf("released owner key keeps owner priority: %+v", k)
	}
	if cs, _ := e.st.ListConnections(t.Context(), "sevslaptop"); len(cs) != 0 {
		t.Fatalf("connection history kept: %+v", cs)
	}
	// The serving process drops the released box's agent at its next heartbeat.
	waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
	fc.Advance(15 * time.Second)
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("released box still connected")
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", e.internal.URL+"/internal/tls-ask?domain=sevslaptop.communitytokens.org", nil)
	if got := doReq(t, req).status; got != 404 {
		t.Fatalf("tls-ask for a released name: %d", got)
	}

	// Another machine can now enroll the name; its card starts with no history.
	next := e.enroll("sevslaptop", testCard("someone-else"), "")
	k, err := e.st.KeyByHash(e.t.Context(), hashSecret(next.ownerKey))
	if err != nil || k.ID == owner.ID || k.OwnerBox != "sevslaptop" {
		t.Fatalf("new owner key %+v %v", k, err)
	}
	fc.Advance(time.Second)
	var c cardJSON
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &c)
	if c.Usage.Requests != 0 || c.HoursOnline != 0 {
		t.Fatalf("new box shows the released box's history: %+v", c)
	}
	if _, err := e.admin("release-name", "nobody"); err == nil {
		t.Fatal("released an unknown name")
	}
}

// TestHeartbeatDropsRevokedToken: a connection on a token that re-enrollment replaced ends at the
// next heartbeat, even when Confirm's own drop missed it.
func TestHeartbeatDropsRevokedToken(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	a := e.connectCard("sevslaptop", en.token, true, &card)
	again := e.beginWith("sevslaptop", card, "", proof{boxToken: en.token})
	key := newKey() // confirmed in the store directly, so nothing drops the connection at Confirm
	if _, _, err := e.st.ConfirmEnrollment(t.Context(), store.Confirm{Code: hashSecret(again.code), MachineID: machineID(card),
		OwnerKey:   store.Key{ID: newKeyID(), Label: keyLabel(key), Hash: hashSecret(key), CreatedAt: fc.Now()},
		TokenUntil: fc.Now().Add(enrollTTL), Now: fc.Now()}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.done:
		t.Fatal("dropped before the heartbeat")
	case <-time.After(50 * time.Millisecond):
	}
	waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
	fc.Advance(15 * time.Second)
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("connection on a revoked token kept")
	}
}

// TestEnrollCodeInHeader: the status and token polls carry the enrollment code in the
// X-Enroll-Code header, which Caddy deletes from its logs; a URL lands in access logs whole. The
// old ?code= form is refused before the code is looked up, even with the header beside it.
func TestEnrollCodeInHeader(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	en := e.begin("sevslaptop", testCard("sevs-mbp"), "")
	var s statusJSON
	e.status(en.code, en.browser).want(t, 200).decode(t, &s)
	if s.State != "redeemed" {
		t.Fatalf("status %+v", s)
	}
	e.token(en.code, en.redeem).want(t, 202)

	const msg = "send the enrollment code in the X-Enroll-Code header"
	q := "?code=" + url.QueryEscape(en.code)
	for _, r := range []apiResp{
		e.do("GET", "/api/enroll/status"+q, nil, "X-Browser-Secret", en.browser),
		e.do("GET", "/api/enroll/status"+q, nil, "X-Enroll-Code", en.code, "X-Browser-Secret", en.browser),
		e.do("GET", "/api/enroll/status?code=", nil, "X-Enroll-Code", en.code, "X-Browser-Secret", en.browser),
		e.do("GET", "/api/enroll/token"+q, nil, "X-Redeem-Secret", en.redeem),
		e.do("GET", "/api/enroll/token"+q, nil, "X-Enroll-Code", en.code, "X-Redeem-Secret", en.redeem),
		e.do("GET", "/api/enroll/token?code=nope", nil, "X-Redeem-Secret", en.redeem),
	} {
		r.wantError(t, 400, msg)
	}
	for _, path := range []string{"/api/enroll/status", "/api/enroll/token"} {
		e.do("GET", path, nil, "X-Browser-Secret", en.browser, "X-Redeem-Secret", en.redeem).
			wantError(t, 404, "unknown enrollment code")
	}

	// The polls by header carry on to the end.
	e.confirm(en.code, en.browser).want(t, 200)
	s = statusJSON{}
	e.status(en.code, en.browser).want(t, 200).decode(t, &s)
	if s.State != "confirmed" {
		t.Fatalf("status %+v", s)
	}
	var tk tokenJSON
	e.token(en.code, en.redeem).want(t, 200).decode(t, &tk)
	if tk.Box != "sevslaptop" || !strings.HasPrefix(tk.Token, "ctt_") {
		t.Fatalf("token %+v", tk)
	}
}

// TestTokenBoundToEnrollment: a box token goes only to the enrollment whose Confirm the box still
// stands on. After release-name, or a later re-enrollment of the box, an earlier Confirm's agent
// collects nothing, and the box token of the machine serving the name keeps working.
func TestTokenBoundToEnrollment(t *testing.T) {
	t.Parallel()
	t.Run("released and enrolled by another machine", func(t *testing.T) {
		e := newGatewayEnv(t, nil)
		a := e.begin("sevslaptop", testCard("machine-a"), "")
		e.confirm(a.code, a.browser).want(t, 200) // A's agent has not collected its token yet
		e.mustAdmin("release-name", "sevslaptop")
		b := e.enroll("sevslaptop", testCard("machine-b"), "")

		e.token(a.code, a.redeem).want(t, 410)
		if box, err := e.st.GetBox(t.Context(), "sevslaptop"); err != nil || box.TokenHash != hashSecret(b.token) {
			t.Fatalf("box %+v %v: B's token replaced", box, err)
		}
		cardB := testCard("machine-b")
		e.connectCard("sevslaptop", b.token, true, &cardB)
		if !e.hub.Online("sevslaptop") {
			t.Fatal("B's token does not serve the box")
		}
	})

	t.Run("enrolled again since Confirm", func(t *testing.T) {
		e := newGatewayEnv(t, nil)
		card := testCard("sevs-mbp")
		sev := e.enroll("sevslaptop", card, "")
		first := e.beginWith("sevslaptop", card, "", proof{boxToken: sev.token})
		e.confirm(first.code, first.browser).want(t, 200) // never collected
		second := e.enrollWith("sevslaptop", card, "", proof{ownerKey: sev.ownerKey})

		e.token(first.code, first.redeem).wantError(t, 410, "box released or enrolled again since Confirm")
		if box, _ := e.st.GetBox(t.Context(), "sevslaptop"); box.TokenHash != hashSecret(second.token) {
			t.Fatal("the earlier Confirm replaced the box token")
		}
		e.connectCard("sevslaptop", second.token, true, &card)
		if !e.hub.Online("sevslaptop") {
			t.Fatal("the latest token does not serve the box")
		}
	})

	t.Run("release-name expires open enrollments", func(t *testing.T) {
		e := newGatewayEnv(t, nil)
		card := testCard("sevs-mbp")
		sev := e.enroll("sevslaptop", card, "")
		var waiting startJSON
		e.startWith(e.invite(), "sevslaptop", "", sev.ownerKey).want(t, 200).decode(t, &waiting)
		redeemed := e.beginWith("sevslaptop", card, "", proof{ownerKey: sev.ownerKey})
		confirmed := e.beginWith("sevslaptop", card, "", proof{ownerKey: sev.ownerKey})
		e.confirm(confirmed.code, confirmed.browser).want(t, 200)
		other := e.enroll("other-box", card, "") // another name's enrollment is left alone

		e.mustAdmin("release-name", "sevslaptop")
		for _, en := range []struct{ code, browser string }{{waiting.Code, waiting.BrowserSecret},
			{redeemed.code, redeemed.browser}, {confirmed.code, confirmed.browser}} {
			var s statusJSON
			e.status(en.code, en.browser).want(t, 200).decode(t, &s)
			if s.State != "expired" {
				t.Errorf("state %q after release-name", s.State)
			}
		}
		e.redeem(waiting.Code, &card).wantError(t, 410, "expired")
		e.confirm(redeemed.code, redeemed.browser).wantError(t, 410, "expired")
		e.token(confirmed.code, confirmed.redeem).wantError(t, 410, "expired")
		if _, err := e.st.GetBox(t.Context(), "sevslaptop"); !errors.Is(err, store.ErrNoRows) {
			t.Fatalf("a released name came back: %v", err)
		}
		var s statusJSON
		e.status(other.code, other.browser).want(t, 200).decode(t, &s)
		if s.State != "confirmed" {
			t.Fatalf("other box's enrollment %q", s.State)
		}
	})
}

// TestEnrollWithoutModels: a card that lists no model redeems and confirms. The box enrolls with
// no models served yet, and its agent shares them once the engine loads them (ADR 0024).
func TestEnrollWithoutModels(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	card.Models = nil
	var st startJSON
	e.start(e.invite(), "sevslaptop", "").want(t, 200).decode(t, &st)
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeem(st.Code, &card).want(t, 200).decode(t, &rd)
	e.confirm(st.Code, st.BrowserSecret).want(t, 200)
	var tok tokenJSON
	e.token(st.Code, rd.RedeemSecret).want(t, 200).decode(t, &tok)
	if tok.Box != "sevslaptop" || tok.Token == "" {
		t.Fatalf("token %+v", tok)
	}
}

// TestReenrollWithOwnerKeyAlone: an existing, enabled box can re-enroll with its valid owner key
// and no invite code (e.g. after losing config.json on a container rebuild). All box history,
// owner key, display name, location, vouches and badges stay intact, and no invite row is used.
func TestReenrollWithOwnerKeyAlone(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	inv1 := e.invite()
	var st1 startJSON
	e.do("POST", "/api/enroll/start", map[string]string{
		"invite": inv1, "box": "sevslaptop", "display_name": "Sev's laptop", "location": "Vancouver",
	}).want(t, 200).decode(t, &st1)
	var rd1 struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeem(st1.Code, &card).want(t, 200).decode(t, &rd1)
	var cf1 confirmJSON
	e.confirm(st1.Code, st1.BrowserSecret).want(t, 200).decode(t, &cf1)
	var tk1 tokenJSON
	e.token(st1.Code, rd1.RedeemSecret).want(t, 200).decode(t, &tk1)

	old := e.connectCard("sevslaptop", tk1.Token, true, &card)
	box0, err := e.st.GetBox(t.Context(), "sevslaptop")
	if err != nil {
		t.Fatal(err)
	}
	owner0, err := e.st.KeyByHash(t.Context(), hashSecret(cf1.OwnerKey))
	if err != nil {
		t.Fatal(err)
	}
	e.insertUsage("sevslaptop", owner0.ID, 200, intp(12), intp(24))
	e.insertUsage("sevslaptop", "k-consumer", 200, intp(5), intp(10))
	e.mustAdmin("vouch", "box", "sevslaptop")
	badgesBefore, err := e.st.Awards(t.Context(), "sevslaptop")
	if err != nil {
		t.Fatal(err)
	}
	// Keep an unused invite in the database to verify re-enrollment leaves invites untouched.
	unusedInv := e.invite()

	// Start re-enrollment with empty invite and the box's valid owner key alone.
	var st2 startJSON
	e.startWith("", "sevslaptop", "", cf1.OwnerKey).want(t, 200).decode(t, &st2)
	if !st2.Taken || !st2.Proved || st2.Code == "" || st2.BrowserSecret == "" {
		t.Fatalf("start without invite: %+v", st2)
	}
	// Redeem with a fresh card and no box token (simulating a lost config.json).
	rebuilt := testCard("sevs-docker")
	rebuilt.Models = append(rebuilt.Models, proto.Model{Name: "qwen2.5:0.5b"})
	var rd2 struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeem(st2.Code, &rebuilt).want(t, 200).decode(t, &rd2)

	var cf2 confirmJSON
	e.confirm(st2.Code, st2.BrowserSecret).want(t, 200).decode(t, &cf2)
	if cf2.OwnerKey != "" || !cf2.OwnerKeyKept || !strings.Contains(cf2.Message, "still works") {
		t.Fatalf("confirm without invite: %+v", cf2)
	}
	select {
	case <-old.done:
	case <-time.After(5 * time.Second):
		t.Fatal("old agent connection kept after Confirm")
	}

	var tk2 tokenJSON
	e.token(st2.Code, rd2.RedeemSecret).want(t, 200).decode(t, &tk2)
	if tk2.Box != "sevslaptop" || !strings.HasPrefix(tk2.Token, "ctt_") || tk2.Token == tk1.Token {
		t.Fatalf("fresh box token %+v (old %q)", tk2, tk1.Token)
	}

	// All existing box state is preserved.
	box1, err := e.st.GetBox(t.Context(), "sevslaptop")
	if err != nil || !box1.CreatedAt.Equal(box0.CreatedAt) || box1.OwnerKeyID != box0.OwnerKeyID ||
		box1.DisplayName != "Sev's laptop" || box1.Location != "Vancouver" ||
		box1.TokenHash != hashSecret(tk2.Token) || box1.MachineID != machineID(rebuilt) {
		t.Fatalf("box after re-enroll %+v (was %+v)", box1, box0)
	}
	if vouches, err := e.st.ActiveVouchers(t.Context(), "box", "sevslaptop"); err != nil || len(vouches) != 1 {
		t.Fatalf("vouches after re-enroll: %+v %v", vouches, err)
	}
	badgesAfter, err := e.st.Awards(t.Context(), "sevslaptop")
	if err != nil || len(badgesAfter) < len(badgesBefore) {
		t.Fatalf("badges after re-enroll: %+v (was %+v) %v", badgesAfter, badgesBefore, err)
	}
	var c cardJSON
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &c)
	if c.Usage.Requests != 2 || c.Usage.Tokens != 51 || len(c.Models) != 2 {
		t.Fatalf("card after re-enroll %+v", c)
	}
	// The unused invite stays unused.
	in, err := e.st.GetInvite(t.Context(), hashSecret(unusedInv))
	if err != nil || in.UsedAt != nil {
		t.Fatalf("unused invite touched: %+v %v", in, err)
	}
	// Old token is rejected; fresh token connects and serves with the original owner key.
	if _, status, err := e.dialAgent(tk1.Token); err == nil || status != 401 {
		t.Fatalf("old token status %d %v", status, err)
	}
	a := e.connectCard("sevslaptop", tk2.Token, true, &rebuilt)
	if got := e.chat("sevslaptop", cf1.OwnerKey, a); got != 200 {
		t.Fatalf("owner key chat after re-enroll: %d", got)
	}
}

// TestReenrollOwnerKeyAloneRejections: skipping an invite is refused for new boxes, disabled
// boxes, invalid or disabled owner keys, and boxes disabled or released before Confirm.
func TestReenrollOwnerKeyAloneRejections(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	sev := e.enroll("sevslaptop", card, "Sev's laptop")
	other := e.enroll("other-box", testCard("other-host"), "")
	var consumer keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200).decode(t, &consumer)

	// New box name with empty invite is refused even with a real owner key.
	e.startWith("", "brand-new", "", sev.ownerKey).wantError(t, 403, "invalid invite")
	e.startWith("", "brand-new", "", "ctk_"+strings.Repeat("a", 32)).wantError(t, 403, "invalid invite")
	e.startWith("", "brand-new", "", "").wantError(t, 403, "invalid invite")

	// Existing box with empty invite and wrong, other, consumer, or box-token secret is refused.
	for _, bad := range []string{"", "ctk_" + strings.Repeat("a", 32), other.ownerKey, consumer.Key, sev.token} {
		e.startWith("", "sevslaptop", "", bad).want(t, 403)
	}

	// Disabled box cannot re-enroll with owner key alone.
	e.mustAdmin("disable-box", "sevslaptop")
	e.startWith("", "sevslaptop", "", sev.ownerKey).wantError(t, 403, "disabled")
	e.exec(`UPDATE boxes SET disabled=0 WHERE name='sevslaptop'`)

	// Disabled owner key cannot re-enroll with owner key alone.
	e.mustAdmin("disable-key", other.confirmedKeyID(e))
	e.startWith("", "other-box", "", other.ownerKey).want(t, 403)

	// Box disabled between start and redeem/confirm is refused at both steps.
	var st startJSON
	e.startWith("", "sevslaptop", "", sev.ownerKey).want(t, 200).decode(t, &st)
	e.mustAdmin("disable-box", "sevslaptop")
	e.redeem(st.Code, &card).wantError(t, 403, "disabled")
	e.exec(`UPDATE boxes SET disabled=0 WHERE name='sevslaptop'`)

	var st2 startJSON
	e.startWith("", "sevslaptop", "", sev.ownerKey).want(t, 200).decode(t, &st2)
	e.redeem(st2.Code, &card).want(t, 200)
	e.mustAdmin("disable-box", "sevslaptop")
	e.confirm(st2.Code, st2.BrowserSecret).wantError(t, 403, "disabled")
	e.exec(`UPDATE boxes SET disabled=0 WHERE name='sevslaptop'`)

	// Owner key disabled between redeem and confirm is refused at confirm.
	var st3 startJSON
	e.startWith("", "sevslaptop", "", sev.ownerKey).want(t, 200).decode(t, &st3)
	e.redeem(st3.Code, &card).want(t, 200)
	e.mustAdmin("disable-key", sev.confirmedKeyID(e))
	e.confirm(st3.Code, st3.BrowserSecret).wantError(t, 403, "disabled")

	// An uninvited enrollment can never create a new box in the store even if Confirm is reached.
	third := e.enroll("third-box", testCard("third-host"), "")
	var st4 startJSON
	e.startWith("", "third-box", "", third.ownerKey).want(t, 200).decode(t, &st4)
	e.redeem(st4.Code, &card).want(t, 200)
	e.mustAdmin("release-name", "third-box")
	e.confirm(st4.Code, st4.BrowserSecret).wantError(t, 410, "expired")
	e.exec(`UPDATE enrollments SET state='redeemed' WHERE code=?`, hashSecret(st4.Code))
	e.confirm(st4.Code, st4.BrowserSecret).want(t, 409)
	if _, err := e.st.GetBox(t.Context(), "third-box"); !errors.Is(err, store.ErrNoRows) {
		t.Fatalf("uninvited Confirm recreated released box: %v", err)
	}
}

// TestReenrollOwnerKeyRateLimit: owner-key re-enrollment starts without an invite are rate-limited
// per owner key (per minute and per 24 hours) so a leaked key cannot flood enrollments, and failed
// uninvited starts are rate-limited per client address.
func TestReenrollOwnerKeyRateLimit(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("sevs-mbp")
	sev := e.enroll("sevslaptop", card, "")
	other := e.enroll("other-box", testCard("other-host"), "")

	// 5 per minute per owner key; the 6th gets 429 with Retry-After.
	for i := 0; i < 5; i++ {
		e.startWith("", "sevslaptop", "", sev.ownerKey).want(t, 200)
	}
	r := e.startWith("", "sevslaptop", "", sev.ownerKey)
	r.wantError(t, 429, "too many")
	if got := r.hdr.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
	// Another box's owner key keeps its own window.
	e.startWith("", "other-box", "", other.ownerKey).want(t, 200)

	// Next minute opens another 5, up to 20 in 24 hours.
	for batch := 1; batch < 4; batch++ {
		fc.Advance(time.Minute)
		for i := 0; i < 5; i++ {
			e.startWith("", "sevslaptop", "", sev.ownerKey).want(t, 200)
		}
	}
	fc.Advance(time.Minute)
	e.startWith("", "sevslaptop", "", sev.ownerKey).wantError(t, 429, "too many")

	// After 24 hours the daily window clears.
	fc.Advance(24 * time.Hour)
	e.startWith("", "sevslaptop", "", sev.ownerKey).want(t, 200)

	// Failed uninvited attempts from one address hit 429 too.
	for i := 0; i < 20; i++ {
		e.startWith("", "sevslaptop", "", "ctk_"+strings.Repeat("b", 32)).want(t, 403)
	}
	bad := e.startWith("", "sevslaptop", "", "ctk_"+strings.Repeat("b", 32))
	bad.wantError(t, 429, "rate limit")
	if got := bad.hdr.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After on bad key flood = %q, want 60", got)
	}
}
