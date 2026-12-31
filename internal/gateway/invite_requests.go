package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// Whoever has no invite asks for one with a form on the landing page (ADR 0099). The gateway checks what they
// typed and writes one mail to the steward with it. No row and no log line holds any of it. The mail leads to
// the desk, where one press makes the invite and the answer.

const inviteRequestsPath = "/api/invite-requests"

// Every limit on the requests stands here. They count apart from the Showcase's mails, so a flood of requests
// holds none of those back.
const (
	inviteRequestsAddress = 3               // in 24 hours from a network address (clientNetwork)
	inviteRequestsDay     = 20              // in 24 hours from everybody together
	inviteRequestLeast    = 3 * time.Second // between opening the form and sending it: the page waits for the rest of it
	maxInviteRequest      = 16 << 10        // the JSON

	// In letters, as the fields of the form have them.
	maxRequestName    = 60
	maxRequestEmail   = 254
	maxRequestThing   = 120 // the computer, and the model
	maxRequestBox     = 32
	maxRequestHeard   = 200
	maxRequestMessage = 1000

	maxMailLine = 990 // bytes: a mail server may refuse a mail for a line of more than 998
)

// inviteRequests is what the limits know. It holds network addresses and hashes for a day, in memory alone.
type inviteRequests struct {
	mu             sync.Mutex  // held while a request is counted and its mail written, so that two that are the same make one
	from, all, had *rateWindow // by network address, together, and by the hash of what was typed
}

func newInviteRequests() *inviteRequests {
	const day = 24 * time.Hour
	return &inviteRequests{from: newRateWindow(day), all: newRateWindow(day), had: newRateWindow(day)}
}

const everybody = "all"

// left is how many more requests the day takes. mu is held.
func (q *inviteRequests) left(now time.Time) int {
	return inviteRequestsDay - len(q.all.prune(everybody, now))
}

// inviteMails reports whether a request reaches the steward and the desk can answer it. An invite works on the
// gateway that made it, so a gateway without the desk takes none.
func (g *Gateway) inviteMails() bool { return g.ShowcaseEntries && mailbox{g.AlertDir}.sends() }

// takesInviteRequests reports whether the landing page has the form.
func (g *Gateway) takesInviteRequests() bool {
	g.inviteRequests.mu.Lock()
	defer g.inviteRequests.mu.Unlock()
	return g.inviteMails() && g.inviteRequests.left(g.now()) > 0
}

// inviteRequest is what the form holds.
type inviteRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Computer string `json:"computer"`
	Model    string `json:"model"`
	Box      string `json:"box"`
	Heard    string `json:"heard"`
	Message  string `json:"message"`

	Website string `json:"website"` // a field that no person sees: a program that fills in every one gives itself away
	Waited  int64  `json:"waited"`  // milliseconds since the form opened
}

// emailRE are the addresses that an answer can go to. It is narrower than the standard: whatever has a meaning in
// a mail link, such as ?, & and %, is out, and so is a second address.
var emailRE = regexp.MustCompile(`^[A-Za-z0-9_+'-]+(\.[A-Za-z0-9_+'-]+)*@([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]*[A-Za-z0-9]$`)

// webAddressRE finds a web address in a name. The steward's answer begins with the name and goes to an address that
// anybody may have typed, so a name with a link in it would have the steward send that link to a third person.
var webAddressRE = regexp.MustCompile(`(?i):\/\/|\bwww\.|\.[a-z]{2,}\/`)

// clean returns the request as the mail has it, or what does not fit.
func (q inviteRequest) clean() (inviteRequest, error) {
	if q.Website != "" || q.Waited < inviteRequestLeast.Milliseconds() {
		return q, errors.New("this looks like a program: write to " + web.ComputeInbox)
	}
	name, err := inviteName(q.Name)
	if err != nil {
		return q, err
	}
	q.Name, q.Email = name, strings.TrimSpace(q.Email)
	if len(q.Email) > maxRequestEmail || !emailRE.MatchString(q.Email) {
		return q, errors.New("email must be one plain address, such as ada@example.org")
	}
	q.Message = cleanEntryText(q.Message)
	for _, f := range []struct {
		field string
		text  *string
		limit int
	}{{"computer", &q.Computer, maxRequestThing}, {"model", &q.Model, maxRequestThing}, {"box", &q.Box, maxRequestBox}, {"heard", &q.Heard, maxRequestHeard}, {"message", &q.Message, maxRequestMessage}} {
		if f.field != "message" {
			*f.text = cleanEntryLine(*f.text)
		}
		if n := utf8.RuneCountInString(*f.text); n > f.limit {
			return q, fmt.Errorf("%s must be %d characters or fewer: this one has %d", f.field, f.limit, n)
		}
	}
	return q, nil
}

// inviteName is the name that a request and an invite's note may have.
func inviteName(typed string) (string, error) {
	name := cleanEntryLine(typed)
	if !strings.ContainsFunc(name, drawsGlyph) {
		return "", errors.New("name is required")
	}
	if n := utf8.RuneCountInString(name); n > maxRequestName {
		return "", fmt.Errorf("name must be %d characters or fewer: this one has %d", maxRequestName, n)
	}
	if webAddressRE.MatchString(name) {
		return "", errors.New("name must have no web address in it")
	}
	return name, nil
}

// requestInvite answers POST /api/invite-requests.
func (g *Gateway) requestInvite(w http.ResponseWriter, r *http.Request) {
	// Another site's page could have its visitors send requests, each from an address of its own.
	if err := http.NewCrossOriginProtection().Check(r); err != nil {
		writeError(w, http.StatusForbidden, "a request for an invite comes from our own page")
		return
	}
	if !g.inviteMails() {
		writeError(w, http.StatusServiceUnavailable, "requests for an invite come by email now: write to "+web.ComputeInbox)
		return
	}
	var typed inviteRequest
	if !decodeJSON(w, r, maxInviteRequest, &typed) {
		return
	}
	req, err := typed.clean()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	link := g.requestLink(req)
	if len(link) > maxMailLine {
		writeError(w, http.StatusBadRequest, "name, email and box are too long together")
		return
	}
	m := inviteMail(req, link)
	q, now, hash := g.inviteRequests, g.now(), hashSecret(m.Text)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.had.prune(hash, now)) == 0 {
		left := q.left(now)
		if left <= 0 {
			tooMany(w, q.all.wait(everybody, now, inviteRequestsDay, inviteRequestsDay), "enough requests for an invite came today: write to "+web.ComputeInbox)
			return
		}
		from := g.clientNetwork(r)
		if tooMany(w, q.from.wait(from, now, inviteRequestsAddress, inviteRequestsAddress), "enough requests for an invite came from your network today: write to "+web.ComputeInbox) {
			return
		}
		if left == 1 {
			m.Text += fmt.Sprintf("\nThis is the last request for now: at most %d come in 24 hours. Until the next one can, the page gives our address in place of the form.\n", inviteRequestsDay)
		}
		if err := (mailbox{g.AlertDir}).put(m); err != nil {
			internalError(w, "invite request", err)
			return
		}
		q.all.allow(everybody, now, inviteRequestsDay, inviteRequestsDay)
		q.had.allow(hash, now, 1, 1)
		g.hub.logf("invite requests: one mail to the steward")
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"sent": true})
}

// requestLink leads to the desk with what the answer needs. The address comes last: it ends in a letter or a
// digit, so a mail program takes the whole link.
func (g *Gateway) requestLink(q inviteRequest) string {
	return fmt.Sprintf("%s/invite#box=%s&name=%s&email=%s", g.hostURL(g.deskHost()), url.QueryEscape(q.Box), url.QueryEscape(q.Name), url.QueryEscape(q.Email))
}

// inviteMail writes the mail about a request. Our words and the one link come first, and theirs stand behind a
// mark with every link in them broken, as in the mails about the Showcase.
func inviteMail(q inviteRequest, link string) mail {
	var b strings.Builder
	b.WriteString("Somebody asks for an invite code. Make the invite and answer here:\n" + link + "\n\n")
	b.WriteString("What they typed. Nobody has checked it, and links in it are broken on purpose:\n")
	for _, f := range [][2]string{{"Name", q.Name}, {"Email", q.Email}, {"Computer and memory", q.Computer}, {"Model and program", q.Model}, {"Box name", q.Box}, {"Heard of us", q.Heard}} {
		if f[1] != "" {
			b.WriteString("> " + f[0] + ": " + defang(f[1]) + "\n")
		}
	}
	if q.Message != "" {
		b.WriteString("> Message:\n")
		for line := range strings.SplitSeq(defang(q.Message), "\n") {
			for len(line) > maxMailLine-2 { // cut it at a space, or between two letters
				cut := maxMailLine - 2
				if i := strings.LastIndexByte(line[:cut], ' '); i > 0 {
					cut = i
				}
				for !utf8.RuneStart(line[cut]) {
					cut--
				}
				b.WriteString("> " + line[:cut] + "\n")
				line = strings.TrimPrefix(line[cut:], " ")
			}
			b.WriteString(strings.TrimSpace("> "+line) + "\n")
		}
	}
	b.WriteString("\nThe site keeps no copy of this, so keep the mail until you have answered. A reply to this mail does not reach them.\n" +
		"Opening the link makes nothing. A device that is not signed in asks for your passkey.\n")
	return mail{Name: "invite-" + randomB32(10), Subject: "Community Tokens: somebody asks for an invite code", Text: b.String()}
}

// ---- On the desk ----

// invitePage is the page that the mail leads to. What the request holds stands in the link's fragment, which
// the browser keeps to itself, so desk.js fills the page in.
func (d *desk) invitePage(w http.ResponseWriter, r *http.Request, _ steward) {
	page(w, http.StatusOK, web.DeskPage("invite", web.DeskInvite{DeskFrame: d.frame(r.Context(), "An invite"), From: web.ComputeInbox}))
}

// makeInvite makes the steward's own invite, as the command invite does, and answers with the words to send.
// The name is all that it hears of a request.
func (d *desk) makeInvite(w http.ResponseWriter, r *http.Request, s steward) {
	name, err := inviteName(r.PostForm.Get("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "The "+err.Error()+", since your answer begins with it. Answer by hand, or let it be.")
		return
	}
	code, err := stewardInvite(r.Context(), d.st, name)
	if err != nil {
		internalError(w, "desk invite", err)
		return
	}
	log.Printf("desk: an invite is made (desk passkey %d)", s.passkey)
	if err := d.st.LogDesk(r.Context(), store.DeskAct{At: d.now(), Revision: "-", Act: "invite", Passkey: s.passkey}); err != nil {
		log.Printf("desk: %v", err) // the invite stands, and nobody could read it again
	}
	writeJSON(w, http.StatusOK, map[string]string{"subject": "Your invite to Community Tokens", "text": fmt.Sprintf(inviteAnswer, name, d.site, code)})
}

// inviteAnswer is Sev's own answer to a request, with the name, the site's address and the code.
const inviteAnswer = `Hi %[1]s,

Welcome aboard! Here's your invite: %[2]s/#invite=%[3]s

Invite code: %[3]s

Looking forward to having you on the network.

Cheers,
Sev`

// stewardInvite makes an invite of the steward's, good for one new box, and returns its code.
func stewardInvite(ctx context.Context, st interface {
	InsertInvite(ctx context.Context, code, note string) error
}, note string) (string, error) {
	code := newSecret(prefixInvite)
	return code, st.InsertInvite(ctx, hashSecret(code), note)
}
