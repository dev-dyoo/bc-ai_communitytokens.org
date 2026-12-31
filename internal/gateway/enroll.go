package gateway

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// Enrollment ties a producer's agent to a box in five steps:
//
//  1. start (browser, with an invite): a single-use code for the install command, and a browser
//     secret only the page that started enrollment holds. State waiting, for 10 minutes.
//  2. redeem (agent, with the code and its machine's card): a redeem secret and a six-character
//     confirmation code, both only for the agent; the agent prints the code. State redeemed.
//  3. status (browser secret): the page shows the machine that redeemed the code.
//  4. confirm (browser secret and the confirmation code, typed by the producer): the box and its
//     owner key exist, the owner key is shown once, and the invite is used (an owner's invite, by a
//     new box alone: invites.go). State confirmed; the agent has 10 more minutes to collect its
//     token. The fifth wrong confirmation code expires the enrollment.
//  5. token (redeem secret): 202 until confirmed, then the box token, once, and only while the
//     box still stands on this enrollment's Confirm.
//
// Status and token are polls, so they carry the code in the X-Enroll-Code header, never the URL.
//
// A waiting or redeemed enrollment past its time is expired. A code read off a projector is of no
// use without the browser secret. A stranger who redeems it first, even with a copy of the
// producer's card, gets the confirmation code; the producer's own agent then gets 409 and prints
// none, so the producer has no code to type and the stranger's agent never goes live.
//
// A taken name is enrolled again only by whoever holds the box: its owner key, presented by the
// browser at start, or its current box token, presented by the agent at redeem. When the box
// exists, is enabled, and its enabled owner key is presented at start, no invite code is required
// (rate-limited per owner key). The enrollment records the owner key id of the box it proved, so
// Confirm accepts it only for that same box. The card proves nothing: every value in it is
// reported by the agent and most are public.

var reservedNames = map[string]bool{"www": true, "api": true, "admin": true, "mail": true, "dl": true, "agent": true, "status": true, "steward": true, "gateway": true, "ssh": true}

// reservedName reports whether no box can take name: reservedNames and the gateways' own cityNames.
func reservedName(name string) bool { return reservedNames[name] || cityNames[name] }

// Confirmation codes: six characters of Crockford base32 (30 random bits), shown in the terminal
// as XXX-XXX and typed on the page.
const (
	confirmAlphabet            = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // no I, L, O, U
	confirmLen                 = 6
	maxConfirmTries            = 5  // the fifth wrong code expires the enrollment
	ownerReenrollPerMinute     = 5  // owner-key-only re-enrollment starts per owner key per minute
	ownerReenrollPerDay        = 20 // owner-key-only re-enrollment starts per owner key per 24 hours
	enrollUninvitedIPPerMinute = 20 // failed uninvited enrollment starts per client address per minute
)

// What an enrollment said of a computer is forgotten once it ended enrollmentKept ago (ADR 0110). Its page
// and its agent ask for minutes, and a day leaves the steward time to look into one that failed.
const (
	enrollmentKept       = 24 * time.Hour
	enrollmentPruneEvery = 24 * time.Hour
)

// StartEnrollmentPrune forgets what old enrollments said of their computers (PruneEnrollments), now and
// once a day until the hub closes.
func (g *Gateway) StartEnrollmentPrune(ctx context.Context) {
	g.startRepeating(ctx, enrollmentPruneEvery, func(ctx context.Context) {
		if err := g.st.PruneEnrollments(ctx, g.now().Add(-enrollmentKept)); err != nil {
			g.hub.logf("old enrollments: %v; they stay until tomorrow", err)
		}
	})
}

// newConfirmCode is what the ct-agent prints for its owner to type.
func newConfirmCode() string { return newCode(confirmLen) }

// newCode is n characters from crypto/rand. 256 is a multiple of 32, so taking five bits of each byte
// keeps every character equally likely.
func newCode(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	for i := range b {
		b[i] = confirmAlphabet[b[i]&31]
	}
	return string(b)
}

// normConfirm reads a typed confirmation code as Crockford base32 does: case, hyphens and spaces
// ignored, O read as 0, I and L as 1.
func normConfirm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r == '-' || unicode.IsSpace(r):
		case r == 'O':
			b.WriteByte('0')
		case r == 'I' || r == 'L':
			b.WriteByte('1')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

const errMsgReservedName = "box name is reserved"

// boxNameRule returns the rule a proposed box name breaks, or "" when it is allowed.
func boxNameRule(name string) string {
	switch {
	case len(name) < 3 || len(name) > 32:
		return "box name must be 3 to 32 characters"
	case !boxNameRE.MatchString(name):
		return "box name must use only lowercase letters, digits and hyphens, and start and end with a letter or digit"
	case reservedName(name):
		return errMsgReservedName
	}
	return ""
}

// machineID describes the computer behind a card, for information only: SHA-256 of its chip,
// memory and OS family, so a rename or an OS update keeps it. Possession decides re-enrollment.
func machineID(c proto.Card) string {
	b, _ := json.Marshal([]any{c.Hardware.Chip, c.Hardware.MemoryGB, osFamily(c.Hardware.OS)})
	return hashSecret(string(b))
}

// osFamily normalizes an OS banner (such as "macOS 26.1", "Ubuntu 24.04.5 LTS", or "Windows 11")
// to its coarse OS family so machine IDs survive OS updates and public cards never publish patch
// versions.
func osFamily(os string) string {
	low := strings.ToLower(strings.TrimSpace(os))
	switch {
	case low == "":
		return ""
	case strings.HasPrefix(low, "macos") || strings.HasPrefix(low, "darwin"):
		return "macOS"
	case strings.HasPrefix(low, "windows"):
		return "Windows"
	}
	return "Linux"
}

// takenMessage answers an enrollment of a taken name that proved no possession.
func takenMessage(box string) string {
	return "box name is taken: enroll it again with its owner key, or from the agent that holds its box token; " +
		"to free the name, the operator runs ct-gateway admin release-name " + box
}

// ownerKeyProves reports whether key is b's owner key and enabled. It looks the key up by its hash.
func (g *Gateway) ownerKeyProves(ctx context.Context, b store.Box, key string) (bool, error) {
	if key == "" || b.OwnerKeyID == "" {
		return false, nil
	}
	k, err := g.st.KeyByHash(ctx, hashSecret(key))
	if errors.Is(err, store.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !k.Disabled && !k.IsExpired(g.now()) && k.ID == b.OwnerKeyID, nil
}

// cardRule returns what a redeemed card lacks, or "".
func cardRule(c *proto.Card) string {
	switch {
	case c == nil:
		return "card is required"
	case strings.TrimSpace(c.Hostname) == "":
		return "card needs the computer's hostname"
	}
	return ""
}

// A box's location is declared by its producer at start, for the dashboard's network panel.
const (
	maxLocation  = 40
	maxMarks     = 4 // marks in a row after a letter: Indic, Hebrew and Vietnamese need 2 or 3
	locationRule = "location must be at most 40 characters of letters, spaces, hyphens, apostrophes and periods"
)

// blankLetters are the Hangul fillers: letters (category Lo) that draw nothing.
var blankLetters = map[rune]bool{'\u115f': true, '\u1160': true, '\u3164': true, '\uffa0': true}

// cleanLocation trims a declared location and checks it: at most maxLocation characters, each a
// letter in any script but the Hangul fillers, a space, a hyphen, an apostrophe (' or ’) or a
// period, with up to maxMarks marks after a letter (the vowel signs and viramas of Indic scripts,
// Hebrew points, a decomposed accent), and at least one letter. More marks would stack over the
// text around them in the network panel's drawing. "" declares none.
func cleanLocation(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxLocation {
		return "", false
	}
	letters, marks, inLetter := 0, 0, false
	for _, r := range s {
		switch {
		case blankLetters[r]:
			return "", false
		case unicode.IsLetter(r):
			letters++
			marks, inLetter = 0, true
		case unicode.Is(unicode.M, r):
			marks++
			if !inLetter || marks > maxMarks {
				return "", false
			}
		case strings.ContainsRune(" -'’.", r):
			inLetter = false
		default:
			return "", false
		}
	}
	return s, s == "" || letters > 0
}

// locationOf reads the location field of a start request: nil when the field is absent, and
// false when it is present and is not a string (null included) or breaks the rule.
func locationOf(raw json.RawMessage) (*string, bool) {
	if raw == nil {
		return nil, true
	}
	var s string
	if string(raw) == "null" || json.Unmarshal(raw, &s) != nil {
		return nil, false
	}
	l, ok := cleanLocation(s)
	return &l, ok
}

// unknownInvite answers an invite this gateway does not hold. Each gateway keeps its own invites, so
// one from another gateway and a mistyped one look the same here and get the same words.
func unknownInvite(gatewayName string) string {
	return "invalid invite: " + gatewayName + " does not know this code. An invite works only on the gateway that made it: " +
		"check the code, and which gateway sent it"
}

// normInvite forgives an invite typed by hand: spaces around it and capitals.
func normInvite(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (g *Gateway) enrollStart(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var req struct {
		Invite      string `json:"invite"`
		Box         string `json:"box"`
		DisplayName string `json:"display_name"`
		OwnerKey    string `json:"owner_key"` // proves possession of a taken name; optional
		// Location is where the box is, as the producer declares it; optional. Confirm stores it on
		// the box; absent keeps a re-enrolled box's own, "" clears it. Read raw, so a value that
		// is not a string gets the location rule rather than the decoder's message.
		Location json.RawMessage `json:"location"`
		// ReferredBy is the box whose link brought this producer in; optional. An owner's invite says
		// itself who made it, whatever stands here.
		ReferredBy string `json:"referred_by"`
	}
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	invite := normInvite(req.Invite)
	ownerKey := strings.TrimSpace(req.OwnerKey)
	box := strings.TrimSpace(req.Box)
	var (
		inviteCode string
		inviter    string // the box whose owner made the invite; "" for the steward's
		b          store.Box
		taken      bool
		proof      string
		location   *string
	)
	if invite != "" {
		var err error
		inviteCode = hashSecret(invite)
		inviter, err = g.inviterOf(sctx, inviteCode)
		msg, refused := refusedInvite(err)
		switch {
		case errors.Is(err, store.ErrNoRows):
			writeError(w, http.StatusForbidden, unknownInvite(g.gatewayNameNow(sctx)))
			return
		case refused:
			writeError(w, http.StatusForbidden, msg)
			return
		case err != nil:
			internalError(w, "enroll start", err)
			return
		}
		if !g.diskHasRoom(w, "no enrollment") { // before the start counts
			return
		}
		if tooMany(w, g.inviteRate.wait("start "+inviteCode, g.now(), inviteStartsMinute, inviteStartsPerDay), errMsgInviteStarts) {
			return
		}
		if rule := boxNameRule(box); rule != "" {
			writeError(w, http.StatusBadRequest, rule)
			return
		}
		var ok bool
		location, ok = locationOf(req.Location)
		if !ok {
			writeError(w, http.StatusBadRequest, locationRule)
			return
		}
		b, err = g.st.GetBox(sctx, box)
		taken = err == nil // the page can say so now; the agent may still prove possession at redeem
		if err != nil && !errors.Is(err, store.ErrNoRows) {
			internalError(w, "enroll start", err)
			return
		}
		if !taken && teamName(box) { // a box that held such a name before keeps it
			writeError(w, http.StatusBadRequest, errMsgReservedName)
			return
		}
		if inviter != "" && !taken {
			err := g.st.OwnerInvitesToday(sctx, g.now())
			if msg, refused := refusedInvite(err); refused {
				writeError(w, http.StatusForbidden, msg)
				return
			}
			if err != nil {
				internalError(w, "enroll start", err)
				return
			}
		}
		if taken && ownerKey != "" {
			ok, err := g.ownerKeyProves(sctx, b, ownerKey)
			if err != nil {
				internalError(w, "enroll start", err)
				return
			}
			if !ok {
				writeError(w, http.StatusConflict, takenMessage(box))
				return
			}
			if inviter != "" { // an owner's invite counts as none for a taken name
				if b.Disabled {
					writeError(w, http.StatusForbidden, "box is disabled")
					return
				}
				if !g.reenrollRoom(w, b) {
					return
				}
			}
			proof = b.OwnerKeyID
		}
	} else {
		if ownerKey == "" {
			writeError(w, http.StatusForbidden, "invalid invite")
			return
		}
		if rule := boxNameRule(box); rule != "" {
			writeError(w, http.StatusBadRequest, rule)
			return
		}
		var ok bool
		location, ok = locationOf(req.Location)
		if !ok {
			writeError(w, http.StatusBadRequest, locationRule)
			return
		}
		var err error
		b, err = g.st.GetBox(sctx, box)
		taken = err == nil
		if err != nil && !errors.Is(err, store.ErrNoRows) {
			internalError(w, "enroll start", err)
			return
		}
		if !taken {
			if !g.enrollUninvitedIP.allow(g.clientNetwork(r), g.now(), enrollUninvitedIPPerMinute, 0) {
				w.Header().Set("Retry-After", "60")
				writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
				return
			}
			writeError(w, http.StatusForbidden, "invalid invite: an invite code is required for a new box")
			return
		}
		ok, err = g.ownerKeyProves(sctx, b, ownerKey)
		if err != nil {
			internalError(w, "enroll start", err)
			return
		}
		if !ok {
			if !g.enrollUninvitedIP.allow(g.clientNetwork(r), g.now(), enrollUninvitedIPPerMinute, 0) {
				w.Header().Set("Retry-After", "60")
				writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
				return
			}
			writeError(w, http.StatusForbidden, "invalid owner key")
			return
		}
		if b.Disabled {
			if !g.enrollUninvitedIP.allow(g.clientNetwork(r), g.now(), enrollUninvitedIPPerMinute, 0) {
				w.Header().Set("Retry-After", "60")
				writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
				return
			}
			writeError(w, http.StatusForbidden, "box is disabled")
			return
		}
		if !g.diskHasRoom(w, "no enrollment") || !g.reenrollRoom(w, b) { // the disk first, before the start counts
			return
		}
		proof = b.OwnerKeyID
	}
	var referredBy string // an owner's invite says itself who made it, and Confirm reads it there
	if ref := strings.ToLower(strings.TrimSpace(req.ReferredBy)); inviter == "" && ref != "" && ref != box && validBoxName(ref) {
		rb, rerr := g.st.GetBox(sctx, ref)
		if rerr == nil && !rb.Disabled {
			referredBy = rb.Name
		} else if rerr != nil && !errors.Is(rerr, store.ErrNoRows) {
			internalError(w, "enroll start", rerr)
			return
		}
	}
	display := clip(req.DisplayName) // empty: Confirm keeps the box's own, or uses the name
	code, browser := newSecret(""), newSecret(prefixSecret)
	expires := time.Unix(g.now().Add(enrollTTL).Unix(), 0).UTC() // stored to the second
	e := store.Enrollment{Code: hashSecret(code), Box: box, DisplayName: display, BrowserSecretHash: hashSecret(browser),
		State: "waiting", ExpiresAt: expires, Invite: inviteCode, Proof: proof, Location: location, ReferredBy: referredBy}
	if err := g.st.InsertEnrollment(sctx, e); err != nil {
		internalError(w, "enroll start", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "browser_secret": browser, "expires_at": expires,
		"command": installCommand(g.baseURL(), code), "box": box, "taken": taken,
		"proved": proof != ""})
}

// reenrollRoom counts a start that b's owner key proved, and answers 429 past the key's limit.
func (g *Gateway) reenrollRoom(w http.ResponseWriter, b store.Box) bool {
	if g.ownerReenroll.allow(b.OwnerKeyID, g.now(), ownerReenrollPerMinute, ownerReenrollPerDay) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, "too many re-enrollment starts for this owner key: try again later")
	return false
}

// enrollment loads code's enrollment and marks it expired once its time has passed. When there is
// none it writes the error and returns false.
func (g *Gateway) enrollment(ctx context.Context, w http.ResponseWriter, code string) (store.Enrollment, bool) {
	e, err := g.st.GetEnrollment(ctx, hashSecret(code))
	if code == "" || errors.Is(err, store.ErrNoRows) {
		writeError(w, http.StatusNotFound, "unknown enrollment code")
		return e, false
	}
	if err != nil {
		internalError(w, "enrollment", err)
		return e, false
	}
	now := g.now()
	if (e.State == "waiting" || e.State == "redeemed") && now.Unix() >= e.ExpiresAt.Unix() {
		if err := g.st.ExpireEnrollment(ctx, e.Code, now); err != nil {
			internalError(w, "enrollment", err)
			return e, false
		}
		e.State = "expired"
	}
	return e, true
}

func (g *Gateway) enrollRedeem(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var req struct {
		Code     string      `json:"code"`
		Card     *proto.Card `json:"card"`
		BoxToken string      `json:"box_token"` // the agent's current token for this box; proves possession
	}
	if !decodeJSON(w, r, maxRedeemBody, &req) {
		return
	}
	e, ok := g.enrollment(sctx, w, req.Code)
	if !ok {
		return
	}
	switch e.State {
	case "waiting":
	case "expired":
		writeError(w, http.StatusGone, "enrollment code expired")
		return
	default:
		writeError(w, http.StatusConflict, "enrollment code already used")
		return
	}
	if rule := cardRule(req.Card); rule != "" {
		writeError(w, http.StatusBadRequest, rule)
		return
	}
	// A taken name needs proof of possession: from start (the owner key) or here (the box token).
	// A redeem without it leaves the enrollment waiting, so it cannot spend the producer's code.
	proof := e.Proof
	b, err := g.st.GetBox(sctx, e.Box)
	switch {
	case errors.Is(err, store.ErrNoRows):
		if e.Invite == "" {
			writeError(w, http.StatusConflict, takenMessage(e.Box))
			return
		}
	case err != nil:
		internalError(w, "enroll redeem", err)
		return
	case e.Invite == "" && b.Disabled:
		writeError(w, http.StatusForbidden, "box is disabled")
		return
	case proof != "" && proof == b.OwnerKeyID:
	case b.OwnerKeyID != "" && secretOK(req.BoxToken, b.TokenHash):
		proof = b.OwnerKeyID
	default:
		writeError(w, http.StatusConflict, takenMessage(e.Box))
		return
	}
	if !g.diskHasRoom(w, "no enrollment") { // the code still waits, so the same command works once there is room
		return
	}
	req.Card.Schedule = nil // the hours come over the agent's connection (scheduleOf), so these take no room on the card
	held, cut := boundCard(*req.Card)
	card, err := json.Marshal(held)
	if err != nil {
		internalError(w, "enroll redeem", err)
		return
	}
	redeem, confirm := newSecret(prefixSecret), newConfirmCode()
	err = g.st.RedeemEnrollment(sctx, e.Code, hashSecret(redeem), hashSecret(confirm), string(card), proof, g.now())
	if errors.Is(err, store.ErrStale) { // redeemed or expired since it was read
		writeError(w, http.StatusConflict, "enrollment code already used")
		return
	}
	if err != nil {
		internalError(w, "enroll redeem", err)
		return
	}
	if cut != "" {
		g.hub.logf("box %s: the card of its enrollment is past the gateway's bounds: %s", e.Box, cut)
	}
	// The confirmation code goes only to the agent, which prints it; never logged, stored as a hash.
	writeJSON(w, http.StatusOK, map[string]string{"redeem_secret": redeem, "box": e.Box, "confirm_code": confirm})
}

// machineView is the machine that redeemed a code, shown only to the browser that started it.
type machineView struct {
	Hostname string       `json:"hostname"`
	Hardware hardwareView `json:"hardware"`
	Engine   engineView   `json:"engine"`
	Models   []modelView  `json:"models"`
}

// polledCode is the enrollment code a status or token poll sends in the X-Enroll-Code header,
// which Caddy deletes from its logs. The old ?code= form is refused (400) before any lookup, since
// a URL lands in access logs whole. On a refusal it writes the error and returns false.
func polledCode(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.URL.Query().Has("code") {
		writeError(w, http.StatusBadRequest, "send the enrollment code in the X-Enroll-Code header")
		return "", false
	}
	return r.Header.Get("X-Enroll-Code"), true
}

func (g *Gateway) enrollStatus(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	code, ok := polledCode(w, r)
	if !ok {
		return
	}
	e, ok := g.enrollment(sctx, w, code)
	if !ok {
		return
	}
	if !secretOK(r.Header.Get("X-Browser-Secret"), e.BrowserSecretHash) {
		writeError(w, http.StatusForbidden, "wrong or missing browser secret")
		return
	}
	resp := struct {
		State     string       `json:"state"`
		Box       string       `json:"box"`
		ExpiresAt time.Time    `json:"expires_at"`
		Machine   *machineView `json:"machine"`
	}{State: e.State, Box: e.Box, ExpiresAt: e.ExpiresAt}
	if e.MachineJSON != "" {
		var c proto.Card
		if err := json.Unmarshal([]byte(e.MachineJSON), &c); err != nil {
			internalError(w, "enroll status", err)
			return
		}
		resp.Machine = &machineView{Hostname: c.Hostname, Hardware: hardwareOf(c.Hardware),
			Engine: engineView{Name: c.Engine.Name}, Models: modelsOf(c.Models)}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (g *Gateway) enrollConfirm(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var req struct {
		Code        string `json:"code"`
		ConfirmCode string `json:"confirm_code"` // as the producer typed it from the agent's terminal
	}
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	e, ok := g.enrollment(sctx, w, req.Code)
	if !ok {
		return
	}
	if !secretOK(r.Header.Get("X-Browser-Secret"), e.BrowserSecretHash) {
		writeError(w, http.StatusForbidden, "wrong or missing browser secret")
		return
	}
	switch e.State {
	case "redeemed":
	case "expired":
		writeError(w, http.StatusGone, "enrollment code expired")
		return
	case "waiting":
		writeError(w, http.StatusConflict, "waiting for the computer to run the command")
		return
	default:
		writeError(w, http.StatusConflict, "already confirmed")
		return
	}
	// Only the browser that started enrollment gets this far, so only it spends the five tries. An
	// empty code cannot match and teaches nothing, so it is not counted.
	typed := normConfirm(req.ConfirmCode)
	if typed == "" {
		writeError(w, http.StatusForbidden, "confirmation code is required: type the code ct-agent printed")
		return
	}
	if !secretOK(typed, e.ConfirmHash) { // constant time, over the hashes
		expired, err := g.st.FailConfirm(sctx, e.Code, maxConfirmTries)
		if err != nil && !errors.Is(err, store.ErrStale) { // stale: confirmed or expired since it was read
			internalError(w, "enroll confirm", err)
			return
		}
		msg := "confirmation code does not match"
		if expired {
			msg += ": that was the fifth wrong code, so this enrollment has expired; start again"
		}
		writeError(w, http.StatusForbidden, msg)
		return
	}
	var c proto.Card
	if err := json.Unmarshal([]byte(e.MachineJSON), &c); err != nil {
		internalError(w, "enroll confirm", err)
		return
	}
	now := g.now()
	key := newKey()
	owner := store.Key{ID: newKeyID(), Label: keyLabel(key), Hash: hashSecret(key), CreatedAt: now, IP: g.clientNetwork(r)}
	ownerID, issued, err := g.st.ConfirmEnrollment(sctx, store.Confirm{Code: e.Code, MachineID: machineID(c), OwnerKey: owner,
		TokenUntil: now.Add(enrollTTL), Now: now})
	msg, refused := refusedInvite(err)
	switch {
	case errors.Is(err, store.ErrNameTaken): // no proof for the box that holds the name now
		writeError(w, http.StatusConflict, takenMessage(e.Box))
		return
	case errors.Is(err, store.ErrBoxDisabled):
		writeError(w, http.StatusForbidden, "box is disabled")
		return
	case errors.Is(err, store.ErrKeyDisabled):
		writeError(w, http.StatusForbidden, "owner key is disabled")
		return
	case refused:
		writeError(w, http.StatusConflict, msg)
		return
	case errors.Is(err, store.ErrStale): // confirmed or expired since it was read
		writeError(w, http.StatusConflict, "enrollment code expired or already confirmed")
		return
	case err != nil:
		internalError(w, "enroll confirm", err)
		return
	}
	// The box's old token is void: an agent still connected with it, or a released name's previous
	// agent, goes now.
	g.hub.drop(e.Box, "Confirm enrolled the box again, which voids the token it connected with")
	log.Printf("box %s: enrollment confirmed (owner key %s)", e.Box, ownerID)
	// The badge for the day it joined, and GPU Contributor from the enrollment's card.
	g.checkBadges(sctx, e.Box, false)

	if !issued { // a re-enrollment: the box keeps its owner key, which is never shown again
		writeJSON(w, http.StatusOK, map[string]any{"box": e.Box, "owner_key_kept": true,
			"message": "This box keeps its owner key: the one you have still works.", "address": g.boxURL(e.Box)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"box": e.Box, "owner_key": key, "address": g.boxURL(e.Box)})
}

func (g *Gateway) enrollToken(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	code, ok := polledCode(w, r)
	if !ok {
		return
	}
	e, ok := g.enrollment(sctx, w, code)
	if !ok {
		return
	}
	if !secretOK(r.Header.Get("X-Redeem-Secret"), e.RedeemSecretHash) {
		writeError(w, http.StatusForbidden, "wrong or missing redeem secret")
		return
	}
	now := g.now()
	switch {
	case e.State == "redeemed":
		writeJSON(w, http.StatusAccepted, map[string]string{"state": e.State})
		return
	case e.State == "expired":
		writeError(w, http.StatusGone, "enrollment code expired")
		return
	case e.BoxTokenHash != "":
		writeError(w, http.StatusGone, "box token already collected")
		return
	case now.Unix() >= e.ExpiresAt.Unix():
		writeError(w, http.StatusGone, "enrollment code expired")
		return
	}
	token := newSecret(prefixToken)
	box, err := g.st.IssueBoxToken(sctx, e.Code, hashSecret(token), now)
	switch {
	case errors.Is(err, store.ErrStale):
		writeError(w, http.StatusGone, "box token already collected")
		return
	case errors.Is(err, store.ErrNoRows): // the box no longer stands on this enrollment's Confirm
		writeError(w, http.StatusGone, "box released or enrolled again since Confirm")
		return
	case err != nil:
		internalError(w, "enroll token", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"box": box, "token": token})
}

// drop closes box's agent connection, if one is up, for the reason why: the box's token is void.
func (h *Hub) drop(box, why string) {
	h.mu.Lock()
	var ac *agentConn
	if b := h.boxes[box]; b != nil {
		ac = b.conn
	}
	h.mu.Unlock()
	if ac != nil {
		ac.closeWith(why)
	}
}
