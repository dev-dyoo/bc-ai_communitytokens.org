package browser

// The three ways that people come for, and how many presses each takes from the front page. Whoever adds a door to the
// site keeps them as short as they are (ADR 0105). Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -count=1 -run 'TestPresses' ./test/browser/

import (
	"context"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/agent"
)

// TestPressesToAsk: Try Public AI, Accept & Start Chatting, Send: three presses to an answer.
func TestPressesToAsk(t *testing.T) {
	skipWithoutBrowser(t)
	s := startChatSite(t)
	eng := startChatEngine(t)
	env := chatEnroll(t, s, eng.url, &chatBuffer{})
	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		if err := agent.Run(ctx, env); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() {
		stop()
		<-ran
	})
	for _, vp := range []chatViewport{{name: "presses-1440", width: 1440, height: 900, scale: 1}, {name: "presses-390", width: 390, height: 844, scale: 1, mobile: true}} {
		t.Run(vp.name, func(t *testing.T) {
			p := newChatTab(t, vp)
			presses := 0
			press := func(sel string) {
				t.Helper()
				presses++
				p.click(sel)
			}
			p.open(s.origin + "/")
			p.wait("the front page", `document.fonts.status === "loaded" && !!document.querySelector("#try-public-ai")`, 10*time.Second)
			press("#try-public-ai")
			for end := time.Now().Add(15 * time.Second); ; { // the click swaps the page under a poll
				_, err := chromedp.Run(p.ctx, chromedp.Poll[chromedp.Void](`location.pathname === "/messenger" && document.querySelector("#status")?.textContent.startsWith("Connected to ")`,
					chromedp.WithPollingInterval(100*time.Millisecond), chromedp.WithPollingTimeout(time.Until(end))))
				if err == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("waiting for the messenger: %v", err)
				}
				pause(t.Context(), 100*time.Millisecond)
			}
			press("#quick-start-btn")
			p.wait("the chat", `document.querySelector("#quick-start").hidden && document.activeElement.id === "message"`, 10*time.Second)
			p.do("write", chromedp.KeyEvent("Hello"))
			press("#send")
			p.waitAnswered(1, 15*time.Second)
			if presses != 3 {
				t.Errorf("an answer takes %d presses, want 3", presses)
			}
		})
	}
}

// TestPressesToShareAndToAKey: Share your computer, Next, Next and Get the command: four presses to the command. Get an
// API key, the tick and Get a key: three to a key. The first screen has the four big buttons it had.
func TestPressesToShareAndToAKey(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, vp := range []viewport{{name: "presses-share-1440", width: 1440, height: 900, scale: 1}, {name: "presses-share-390", width: 390, height: 844, scale: 1, mobile: true}} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			presses := 0
			press := func(sel string) {
				t.Helper()
				presses++
				p.click(sel)
			}
			openSteps(p, s, "/")
			if n := eval[int](p, "the big buttons", `[...document.querySelectorAll("#try-public-ai, .begin a")].filter((a) => a.checkVisibility()).length`); n != 4 {
				t.Errorf("the first screen has %d big buttons, want 4", n)
			}
			press("#share-compute") // it opens the first step too
			p.stands("share 1; Step 1 of 4; Do you have a model running?")
			press(".door.open [data-next]")
			p.stands("share 2; Step 2 of 4; Where will it join?")
			p.fill("#invite", invited(t, s))
			press(".door.open [data-next]")
			p.stands("share 3; Step 3 of 4; What is it called?")
			p.fill("#box", "studio-"+vp.name[len("presses-share-"):])
			press("#start-button")
			p.stands("share 4; Step 4 of 4; Run one command on it")
			if presses != 4 {
				t.Errorf("the command takes %d presses, want 4", presses)
			}

			openSteps(p, s, "/")
			presses = 0
			press(`.begin a[href="#get-an-api-key"]`)
			p.stands("key 1; Step 1 of 2; Read the notice")
			press("#accept")
			press("#key-button")
			p.stands("key 2; Step 2 of 2; Your key")
			if presses != 3 {
				t.Errorf("a key takes %d presses, want 3", presses)
			}
			p.finish(s)
		})
	}
}
