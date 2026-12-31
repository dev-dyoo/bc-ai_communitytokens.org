package web

import (
	"regexp"
	"strings"
	"testing"
)

// TestInviteButton (ADR 0086): an owner invites a friend at YourBox.exe, above the way online
// for themselves. Invite a friend on the hero profile and on a box's card in the dashboard leads there, and
// neither page has a second way that copies a link without an invite. The page states the days and the
// places once the gateway gave them.
func TestInviteButton(t *testing.T) {
	hero, dash := squash(read(t, "hero.html")), squash(read(t, "dashboard.html"))
	for _, want := range []string{
		`<button type="button" id="hero-invite" class="btn">Invite a friend</button>`,
		`<h3 id="own-invite-title" tabindex="-1">Invite a friend</h3>`,
		`<p id="own-invite-line">Bring a friend's computer. Your link lets one computer in.</p>`,
		`<button type="button" class="btn go" id="own-invite-make" aria-describedby="own-invite-line">Make an invite link</button>`,
		`<p id="own-invite-result" class="message" role="status"></p>`,
		"Its owner key makes an invite link for a friend and opens two windows",
	} {
		if !strings.Contains(hero, want) {
			t.Errorf("hero.html lacks %q", want)
		}
	}
	if invite, share := strings.Index(hero, `id="invite-a-friend"`), strings.Index(hero, "panel own-share"); invite < 0 || invite > share {
		t.Errorf("the invite stands at %d and the way online at %d, want the invite first", invite, share)
	}
	_, panel, _ := strings.Cut(hero, `id="invite-a-friend"`)
	panel, _, _ = strings.Cut(panel, "panel own-share")
	if m := regexp.MustCompile(`[0-9]`).FindString(visible(`<div ` + panel + `">`)); panel == "" || m != "" {
		t.Errorf("the invite's part is missing, or states a figure before the gateway gave one: %q", m)
	}
	if !strings.Contains(dash, `<a class="btn" data-f="invite">Invite a friend</a>`) {
		t.Error("a card in the dashboard lacks the way to the invite")
	}
	if !strings.Contains(read(t, "dashboard.js"), `f.invite.href = "/hero/" + encodeURIComponent(name) + "#invite-a-friend";`) {
		t.Error("dashboard.js leads somewhere else than to the invite on the box's hero profile")
	}
	for _, name := range []string{"hero.html", "hero.js", "dashboard.html", "dashboard.js"} {
		text := read(t, name)
		if name == "hero.js" { // Share yours too leads a visitor to the form with the box as who sent them, and no button copies that
			text = strings.Replace(text, `const share = "/?ref=" + encodeURIComponent(card.name) + "#share-your-computer";`, "", 1)
		}
		if strings.Contains(text, "Copy invite link") || strings.Contains(text, `"/?ref="`) {
			t.Errorf("%s still copies a link without an invite", name)
		}
	}
	js := read(t, "own-box.js")
	if want := `"My computer answers people's questions on Community Tokens. Would yours like to join? This link lets one computer in:"`; !strings.Contains(js, want) {
		t.Errorf("own-box.js lacks the message for the share sheet: %s", want)
	}
	// The link and its code stay in the page: the script has no way to the address, the title or a store.
	if m := regexp.MustCompile(`document\.title|\blocation\.|\bhistory\.|localStorage|sessionStorage|indexedDB|document\.cookie|console\.`).FindString(js); m != "" {
		t.Errorf("own-box.js uses %q, where a link or a code could be left behind", m)
	}
}
