package gateway

import (
	"bytes"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestGatewayInviteHoldsItsID: an invite made for one id and one address enrolls that pair alone. A
// gateway invited under its own id cannot take another's, and the refusal leaves both invites good.
func TestGatewayInviteHoldsItsID(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock())
	_, _, pub := genConstellationKey(t)
	const rogueURL, trueURL = "https://rogue.example.org", "https://frankfurt.example.org"
	rogue := adminOut(t, e, "gateway-invite", "Fraser", "--id", "fraser", "--url", rogueURL)
	frankfurt := adminOut(t, e, "gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", trueURL)

	enrollGateway(t, e, rogue, "frankfurt", rogueURL, pub).wantError(t, http.StatusForbidden, "another id")
	enrollGateway(t, e, frankfurt, "frankfurt", rogueURL, pub).wantError(t, http.StatusForbidden, "another address")
	enrollGateway(t, e, frankfurt, "frankfurt", trueURL, pub).want(t, http.StatusCreated)
	enrollGateway(t, e, rogue, "fraser", rogueURL, pub).want(t, http.StatusCreated)
}

// TestCityIDsAreHeld: the ids of the cities' gateways enroll on an invite tied to that id alone. An
// untied invite is refused for them and stays good for another id.
func TestCityIDsAreHeld(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock())
	_, _, pub := genConstellationKey(t)
	untied := adminOut(t, e, "gateway-invite", "Any steward", "--untied")
	for _, id := range []string{"frankfurt", "singapore", "vancouver"} {
		enrollGateway(t, e, untied, id, "https://rogue.example.org", pub).wantError(t, http.StatusForbidden, id+" is held")
		tied := adminOut(t, e, "gateway-invite", id, "--id", id, "--url", "https://"+id+".example.org")
		enrollGateway(t, e, tied, id, "https://"+id+".example.org", pub).want(t, http.StatusCreated)
	}
	enrollGateway(t, e, untied, "fraser", "https://fraser.example.org", pub).want(t, http.StatusCreated)
}

// TestGatewayInviteForms: --id and --url go together, with one dash or two and with = or a space.
// An invite tied to nothing takes --untied. Every other form is refused before an invite is made, so
// a mistyped flag or a bare address never ends up in the note of an untied invite.
func TestGatewayInviteForms(t *testing.T) {
	const u = "https://fraser.example.org"
	for _, args := range [][]string{
		{"Fraser", "--id", "fraser", "--url", u},
		{"Fraser", "-id", "fraser", "-url", u},
		{"Fraser", "-id=fraser", "--url=" + u},
		{"--url", u, "--id", "Fraser", "Fraser", "Valley"},
	} {
		e := newGatewayEnv(t, nil)
		_, _, pub := genConstellationKey(t)
		invite := adminOut(t, e, append([]string{"gateway-invite"}, args...)...)
		enrollGateway(t, e, invite, "other", u, pub).wantError(t, http.StatusForbidden, "another id")
		enrollGateway(t, e, invite, "fraser", u, pub).want(t, http.StatusCreated)
	}

	e := newGatewayEnv(t, nil)
	for _, args := range [][]string{
		{"Fraser"},
		{"Fraser", u},
		{"Fraser", "--url", u},
		{"Fraser", "--id", "fraser"},
		{"Fraser", "--untied", "--url", u},
		{"Fraser", "--untied", "--id", "fraser"},
		{"Fraser", "--untied", "--untied"},
		{"Fraser", "--untied", u},
		{"Fraser", "--untied", "-x"},
		{"Fraser", "-untie"},
		{"Fraser -url " + u, "--untied"},
		{"--untied"},
		{"Fraser", "--id", "fraser", "--id", "fraser", "--url", u},
		{"Fraser", "--id", "a", "--url", u},
		{"Fraser", "--id", "self", "--url", u},
		{"Fraser", "--id", "--url", u},
		{"Fraser", "--id", "fraser", "--url", u, "--opt-in"},
	} {
		var out bytes.Buffer
		if err := runAdmin(t.Context(), e.st, append([]string{"gateway-invite"}, args...), &out, time.Now); err == nil || out.Len() > 0 {
			t.Errorf("%q: err %v, printed %d bytes", args, err, out.Len())
		}
	}
	if invites, err := e.st.ListGatewayInvites(t.Context()); err != nil || len(invites) != 0 {
		t.Errorf("refused commands left %d invites, err %v", len(invites), err)
	}
}

// TestGatewayInvitesListedAndWithdrawn: gateway-invites lists the unused invites with what each is
// tied to and a REF, and never an invite. withdraw-gateway-invite takes one REF back: that invite is
// then unknown, and the others stay good.
func TestGatewayInvitesListedAndWithdrawn(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, _, pub := genConstellationKey(t)
	if out := e.mustAdmin("gateway-invites"); strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "REF") {
		t.Errorf("with no invite it printed %q, want the heading alone", out)
	}
	used := adminOut(t, e, "gateway-invite", "Used", "--id", "used", "--url", "https://used.example.org")
	enrollGateway(t, e, used, "used", "https://used.example.org", pub).want(t, http.StatusCreated)
	tied := adminOut(t, e, "gateway-invite", "Fraser", "steward", "--id", "fraser", "--url", "https://fraser.example.org")
	untied := adminOut(t, e, "gateway-invite", "Anyone", "--untied")

	list := e.mustAdmin("gateway-invites")
	refs := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(list), "\n")[1:] {
		f := strings.Fields(line)
		if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(f[0]) {
			t.Fatalf("REF %q in %q", f[0], line)
		}
		refs[f[len(f)-1]] = f[0]
		switch {
		case strings.Contains(line, "Fraser steward"):
			if !slices.Contains(f, "fraser") || !slices.Contains(f, "https://fraser.example.org") {
				t.Errorf("the tied invite is listed as %q", line)
			}
		case strings.Contains(line, "Anyone"):
			if n := strings.Count(line, " any "); n != 2 {
				t.Errorf("the untied invite is listed as %q", line)
			}
		default:
			t.Errorf("listed %q", line)
		}
	}
	if len(refs) != 2 {
		t.Fatalf("listed:\n%s", list)
	}
	for _, inv := range []string{used, tied, untied} {
		if strings.Contains(list, inv) || strings.Contains(list, strings.TrimPrefix(inv, prefixGatewayInvite)) {
			t.Error("the list shows an invite")
		}
	}

	if out := e.mustAdmin("withdraw-gateway-invite", refs["steward"]); !strings.Contains(out, "withdrawn") {
		t.Errorf("withdraw printed %q", out)
	}
	enrollGateway(t, e, tied, "fraser", "https://fraser.example.org", pub).wantError(t, http.StatusUnauthorized, "unknown gateway invite")
	if out := e.mustAdmin("gateway-invites"); strings.Contains(out, "Fraser") || !strings.Contains(out, "Anyone") {
		t.Errorf("after the withdrawal:\n%s", out)
	}
	// A REF that is gone, of a used invite, cut short, or an invite pasted in its place changes
	// nothing, and the message repeats none of it.
	for _, ref := range []string{refs["steward"], hashSecret(used)[:12], refs["Anyone"][:6], "", untied} {
		var out bytes.Buffer
		err := runAdmin(t.Context(), e.st, []string{"withdraw-gateway-invite", ref}, &out, fc.Now)
		if err == nil || strings.Contains(err.Error(), untied) {
			t.Errorf("withdrawing a REF of %d characters: %v", len(ref), err != nil)
		}
	}
	enrollGateway(t, e, untied, "open", "https://open.example.org", pub).want(t, http.StatusCreated)
}

// TestHubTakesTheAddressesAgentsTake: the hub refuses an address ct-agent leaves out of the list, so
// a steward approves no gateway a person cannot join. A name in another script gets a message that
// asks for its ASCII form, and that form passes.
func TestHubTakesTheAddressesAgentsTake(t *testing.T) {
	e := newGatewayEnv(t, nil)
	_, _, pub := genConstellationKey(t)
	untied := adminOut(t, e, "gateway-invite", "Fraser", "--untied")
	enrollGateway(t, e, adminOut(t, e, "gateway-invite", "Moved", "--untied"), "moved", "https://moved.example.org", pub).want(t, http.StatusCreated)
	for _, u := range []string{
		"https://fr\u0430nkfurt.example.org", // a Cyrillic letter that looks like an a
		"https://b\u00fccher.example.org",
		"https://127.1", "https://2130706433", "https://0x7f.1", "https://localhost.", "https://under_score.example.org", "https://-a.example.org",
		"https://metadata.google.internal", "https://router.lan", "https://nas.home.arpa",
		"https://a.example.org:99999", "https://a.example.org:0",
	} {
		why := "ASCII"
		if strings.HasPrefix(u, "https://a.example.org:") {
			why = "port"
		}
		for _, args := range [][]string{{"gateway-invite", "IDN", "--id", "idn", "--url", u}, {"gateway-url", "moved", u}} {
			if err := runAdmin(t.Context(), e.st, args, &bytes.Buffer{}, time.Now); err == nil || !strings.Contains(err.Error(), why) {
				t.Errorf("%q: %v", args, err)
			}
		}
		enrollGateway(t, e, untied, "idn", u, pub).wantError(t, http.StatusBadRequest, why)
	}
	enrollGateway(t, e, untied, "idn", "https://xn--bcher-kva.example.org", pub).want(t, http.StatusCreated)
}
