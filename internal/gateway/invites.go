package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// The owner of a box invites others (ADR 0086). An invite's code is shown once, in the answer that made
// it, and stored as a hash. It makes one new box on this gateway, and the new box is referred to the
// inviter from the invite itself. Every route here takes the box's own owner key (authThisBox).

const (
	invitesPerMinute     = 10 // invites asked for with one owner key, the refused ones included
	invitesPerDay        = 30
	inviteAddressMinute  = 20 // and from one client address (clientNetwork)
	inviteAddressPerDay  = 100
	inviteReadsPerMinute = 30 // lists and takings back with one owner key: each reads the box's calls
	inviteStartsMinute   = 10 // enrollments started with one invite, the steward's too: each is a row in the database
	inviteStartsPerDay   = 40
	inviteDay            = "2006-01-02"
	branchFlag           = "--branch"
	errMsgNoOpenInvite   = "this box has no open invite with that id"
	errMsgInvitesTooMany = "too many invites asked for: try again later"
	errMsgInviteReads    = "too many requests about this box's invites: try again in a minute"
	errMsgInviteStarts   = "too many tries with this invite: try again later"
)

// tooMany answers 429 when a rate window makes the caller wait, and says for how long.
func tooMany(w http.ResponseWriter, wait time.Duration, msg string) bool {
	if wait == 0 {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
	writeError(w, http.StatusTooManyRequests, msg)
	return true
}

// refusedInvite is the answer for an invite that this gateway knows and that brings nobody, and whether
// err says so.
func refusedInvite(err error) (string, bool) {
	switch {
	case errors.Is(err, store.ErrInviteUsed):
		return "invite already used", true
	case errors.Is(err, store.ErrInviteEnded):
		return "this invite has ended: ask the person who sent it for another", true
	case errors.Is(err, store.ErrInvitesOff):
		return "invites from owners are off on this gateway for now: try this one again later", true
	case errors.Is(err, store.ErrInvitesToday):
		return "invites from owners have brought as many computers today as this gateway takes in a day: try this one again tomorrow", true
	}
	return "", false
}

// inviterOf looks up an invite by its hash, the steward's first, and returns the box whose owner made it,
// "" for the steward's. The error is store.ErrNoRows for an invite this gateway does not hold, or one
// that refusedInvite knows.
func (g *Gateway) inviterOf(ctx context.Context, code string) (string, error) {
	in, err := g.st.GetInvite(ctx, code)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return g.st.OwnerInviteInviter(ctx, code, g.now())
	case err == nil && in.UsedAt != nil:
		return "", store.ErrInviteUsed
	}
	return "", err
}

// noInvite is a refusal of the store's (InviteStanding.Refusal) as a word for the page and a sentence for
// the owner of a box with that many places; both "" when err is none.
func noInvite(err error, places int) (reason, message string) {
	switch {
	case errors.Is(err, store.ErrInvitesOff):
		return "off", "invites from owners are off on this gateway for now"
	case errors.Is(err, store.ErrInvitesStopped):
		return "stopped", "the gateway's steward has stopped invites from this box"
	case errors.Is(err, store.ErrInvitesNoCall):
		return "no_call_yet", "a box may invite once it has answered a call made with a key other than its own"
	case errors.Is(err, store.ErrInvitesFull):
		return "full", fmt.Sprintf("this box may have %s out at a time: a place is free again when a new box answers its first call for another key, "+
			"or when you take back an invite that is still open", invites(places))
	}
	return "", ""
}

// invites is n with its unit.
func invites(n int) string {
	if n == 1 {
		return "1 invite"
	}
	return strconv.Itoa(n) + " invites"
}

// makeInvite makes an invite for the box in the address (POST /api/boxes/{name}/invites).
func (g *Gateway) makeInvite(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	b, ok := g.authThisBox(sctx, w, r, "invites")
	if !ok || !decodeJSON(w, r, maxJSONBody, &struct{}{}) {
		return
	}
	now := g.now()
	// The key first: what an owner asks past their own limit counts against nobody else at the address.
	if tooMany(w, g.inviteRate.wait("key "+b.OwnerKeyID, now, invitesPerMinute, invitesPerDay), errMsgInvitesTooMany) ||
		tooMany(w, g.inviteRate.wait("address "+g.clientNetwork(r), now, inviteAddressMinute, inviteAddressPerDay), errMsgInvitesTooMany) {
		return
	}
	code := newSecret(prefixInvite)
	inv, standing, err := g.st.CreateOwnerInvite(sctx, hashSecret(code), b.Name, b.OwnerKeyID, now)
	if reason, message := noInvite(err, standing.Places); reason != "" {
		status := http.StatusForbidden
		if reason == "full" {
			status = http.StatusConflict
		}
		writeError(w, status, message)
		return
	}
	if errors.Is(err, store.ErrNoRows) { // the box or its owner key went since it was read
		writeError(w, http.StatusUnauthorized, "invalid key")
		return
	}
	if err != nil {
		internalError(w, "invites", err)
		return
	}
	log.Printf("box %s: made invite %s", b.Name, inv.Ref())
	writeJSON(w, http.StatusOK, struct {
		openInviteView
		Code    string `json:"code"`
		Link    string `json:"link"`
		CanMake int    `json:"can_make"`
	}{openInviteOf(inv), code, g.inviteLink(b.Name, code), standing.More()})
}

// inviteLink is the link an owner sends. The code stands after the #, which a browser keeps to itself, so
// opening the link sends it to no server. A script on the page can read it.
func (g *Gateway) inviteLink(box, code string) string {
	return g.baseURL() + "/?ref=" + box + "#invite=" + code
}

type openInviteView struct {
	ID     string    `json:"id"` // for taking it back; it tells nothing of the code
	MadeAt time.Time `json:"made_at"`
	EndsAt time.Time `json:"ends_at"`
}

func openInviteOf(i store.OwnerInvite) openInviteView {
	return openInviteView{ID: i.Ref(), MadeAt: i.CreatedAt, EndsAt: i.EndsAt}
}

// broughtView is a box that joined through the owner's.
type broughtView struct {
	Box         string     `json:"box"`
	JoinedAt    time.Time  `json:"joined_at"`
	WithInvite  bool       `json:"with_invite"`   // with the owner's invite; false for the steward's invite and the owner's link
	FirstCallAt *time.Time `json:"first_call_at"` // its first call for another key, counted by the gateway; null while there is none
	Left        bool       `json:"left"`          // the box is off the network since: it left, or the steward released or disabled it
	HoldsPlace  bool       `json:"holds_place"`
}

type invitedByView struct {
	Box  string `json:"box"`
	Left bool   `json:"left"` // that box is off the network since; its name may be another's now
}

// listInvites answers the owner of the box in the address with its invites, whom they brought, and who
// invited this box (GET /api/boxes/{name}/invites).
func (g *Gateway) listInvites(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	b, ok := g.authThisBox(sctx, w, r, "invites")
	if !ok || tooMany(w, g.inviteReads.wait(b.OwnerKeyID, g.now(), inviteReadsPerMinute, 0), errMsgInviteReads) {
		return
	}
	in, err := g.st.ReadOwnerInvites(sctx, b.Name, g.now())
	if errors.Is(err, store.ErrNoRows) { // the box went since it was read
		writeError(w, http.StatusUnauthorized, "invalid key")
		return
	}
	if err != nil {
		internalError(w, "invites", err)
		return
	}
	v := struct {
		Box       string           `json:"box"`
		InvitedBy *invitedByView   `json:"invited_by"`
		Places    int              `json:"places"`
		Days      int              `json:"days"`
		CanMake   int              `json:"can_make"`
		Reason    string           `json:"reason"`
		Message   string           `json:"message"`
		Open      []openInviteView `json:"open"`
		Brought   []broughtView    `json:"brought"`
	}{Box: b.Name, Places: in.Standing.Places, Days: in.Standing.Days, CanMake: in.Standing.More(), Open: []openInviteView{}, Brought: []broughtView{}}
	v.Reason, v.Message = noInvite(in.Standing.Refusal(), in.Standing.Places)
	if in.InvitedBy != "" {
		v.InvitedBy = &invitedByView{Box: in.InvitedBy, Left: in.InviterLeft}
	}
	for _, i := range in.Open {
		v.Open = append(v.Open, openInviteOf(i))
	}
	for _, f := range in.Brought {
		v.Brought = append(v.Brought, broughtView{Box: f.Box, JoinedAt: f.JoinedAt, WithInvite: f.WithInvite, FirstCallAt: f.FirstCall,
			Left: f.Left, HoldsPlace: f.HoldsPlace()})
	}
	writeJSON(w, http.StatusOK, v)
}

// takeBackInvite ends an open invite of the box in the address (DELETE /api/boxes/{name}/invites/{id}).
func (g *Gateway) takeBackInvite(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	b, ok := g.authThisBox(sctx, w, r, "invites")
	if !ok || tooMany(w, g.inviteReads.wait(b.OwnerKeyID, g.now(), inviteReadsPerMinute, 0), errMsgInviteReads) {
		return
	}
	switch err := g.st.TakeBackOwnerInvite(sctx, b.Name, r.PathValue("id"), g.now()); {
	case errors.Is(err, store.ErrNoRows):
		writeError(w, http.StatusNotFound, errMsgNoOpenInvite)
	case err != nil:
		internalError(w, "invites", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// adminInvites runs the steward's commands for the owners' invites. The serving gateway reads each change
// at the next request.
func adminInvites(ctx context.Context, st *store.Store, cmd string, rest []string, out io.Writer, now time.Time) error {
	say := func(format string, a ...any) error {
		if _, err := fmt.Fprintf(out, format, a...); err != nil {
			return fmt.Errorf("%s is done, but writing its result failed: %w", cmd, err)
		}
		return nil
	}
	if cmd == "owner-invites" {
		return ownerInvites(ctx, st, rest, say)
	}
	box, branch := "", false
	if len(rest) == 2 && rest[1] == branchFlag && (cmd == "invites-off" || cmd == "invites-on") {
		rest, branch = rest[:1], true
	}
	switch {
	case len(rest) == 1:
		box = strings.TrimSpace(rest[0])
	case len(rest) > 1 || cmd != "invite-tree":
		return fmt.Errorf("%s needs one BOX\n%s", cmd, AdminUsage)
	}
	if cmd == "invite-tree" {
		return inviteTree(ctx, st, box, now, say)
	}
	var open, changed int
	var stopped bool
	var err error
	switch {
	case cmd == "void-invites":
		open, stopped, err = st.VoidOwnerInvites(ctx, box, now)
	case branch:
		changed, open, err = st.SetBranchInvitesOff(ctx, box, cmd == "invites-off", now)
	default:
		open, err = st.SetInvitesOff(ctx, box, cmd == "invites-off", now)
	}
	switch {
	case errors.Is(err, store.ErrNoRows):
		return fmt.Errorf("no box %s", box)
	case err != nil:
		return err
	case cmd == "void-invites" && stopped:
		return say("box %s: %s ended; it makes no more, since invites-off stopped it\n", box, invites(open))
	case cmd == "void-invites":
		return say("box %s: %s ended; it may make new ones: invites-off %s stops that\n", box, invites(open), box)
	case branch && cmd == "invites-off":
		return say("%s from %s down: none makes more invites; %s ended\n", boxCount(changed), box, invites(open))
	case branch:
		return say("%s from %s down may invite again\n", boxCount(changed), box)
	case cmd == "invites-on":
		return say("box %s may invite again\n", box)
	case open > 0:
		return say("box %s makes no more invites; %d open still work until void-invites %s\n", box, open, box)
	}
	return say("box %s makes no more invites; it has 0 open\n", box)
}

// boxCount is n with its unit.
func boxCount(n int) string {
	if n == 1 {
		return "1 box"
	}
	return strconv.Itoa(n) + " boxes"
}

// ownerInvites shows or sets the steward's numbers.
func ownerInvites(ctx context.Context, st *store.Store, rest []string, say func(string, ...any) error) error {
	bad := fmt.Errorf("owner-invites takes PLACES (0 to %d; 0 turns them off), DAYS (1 to %d) and BOXES (1 to %d), or --clear\n%s",
		store.MaxOwnerInvites, store.MaxOwnerInviteDays, store.MaxOwnerInviteBoxes, AdminUsage)
	numbers := []struct {
		name        string
		least, most int
	}{
		{store.SettingOwnerInvites, 0, store.MaxOwnerInvites},
		{store.SettingOwnerInviteDays, 1, store.MaxOwnerInviteDays},
		{store.SettingOwnerInviteBoxes, 1, store.MaxOwnerInviteBoxes},
	}
	set := map[string]string{}
	switch {
	case len(rest) == 1 && rest[0] == "--clear":
		for _, n := range numbers {
			set[n.name] = ""
		}
	case len(rest) > len(numbers):
		return bad
	default:
		for i, a := range rest {
			n, err := strconv.Atoi(strings.TrimSpace(a))
			if err != nil || n < numbers[i].least || n > numbers[i].most {
				return bad
			}
			set[numbers[i].name] = strconv.Itoa(n)
		}
	}
	for name, v := range set {
		if err := st.SetSetting(ctx, name, v); err != nil {
			return err
		}
	}
	n, err := st.OwnerInviteNumbers(ctx)
	if err != nil {
		return err
	}
	if n.Places == 0 {
		return say("owners' invites are off: owners make none, and the open ones bring nobody until this is 1 or more\n")
	}
	return say("each box may have %s out at a time, a new one works for %d days, and together they bring at most %s in 24 hours\n",
		invites(n.Places), n.Days, boxCount(n.BoxesADay))
}

// inviteTree writes who invited whom (store.InviteTree), a line for each box.
func inviteTree(ctx context.Context, st *store.Store, root string, now time.Time, say func(string, ...any) error) error {
	boxes, err := st.InviteTree(ctx, root, now)
	if errors.Is(err, store.ErrNoRows) {
		return fmt.Errorf("no box %s", root)
	}
	if err != nil {
		return err
	}
	for _, b := range boxes {
		if err := say("%s%s\n", strings.Repeat("  ", b.Depth), treeLine(b)); err != nil {
			return err
		}
	}
	return nil
}

func treeLine(b store.InvitedBox) string {
	s := b.Box + "  joined " + b.JoinedAt.Format(inviteDay)
	switch {
	case b.WithInvite:
		s += " with an invite"
	case b.InvitedBy != "":
		s += " with a link"
	}
	switch {
	case b.Left:
		s += ", has left"
	case b.FirstCall != nil:
		s += ", first call " + b.FirstCall.Format(inviteDay)
	default:
		s += ", no call yet"
	}
	if b.Open > 0 {
		s += ", " + invites(b.Open) + " open"
	}
	if b.Stopped {
		s += ", invites stopped"
	}
	if b.Disabled {
		s += ", disabled"
	}
	if b.Depth == 0 && b.InvitedBy != "" { // the line above says it for the others
		s += ", invited by " + b.InvitedBy
		if b.InviterLeft {
			s += ", which has left"
		}
	}
	return s
}
