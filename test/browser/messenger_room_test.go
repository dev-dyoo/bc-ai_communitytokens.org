package browser

// The room behind an empty conversation of the messenger. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -count=1 -run 'TestMessengerRoom' ./test/browser/

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// jsRoom is where the room lies on the screen, with the height of its wall and floor. The card and the line of the
// assistant stand in front of it and the cornice runs above it, so they are out of sight while the test looks.
const jsRoom = `(() => {
	if (!document.adoptedStyleSheets.length) {
		const s = new CSSStyleSheet();
		s.replaceSync("#quick-start, .convo > .hint { visibility: hidden !important; } .transcript { background-image: none !important; }");
		document.adoptedStyleSheets = [s];
	}
	const convo = document.querySelector(".convo:not([hidden])"), r = convo.getBoundingClientRect();
	return JSON.stringify({ left: r.left, top: r.top, right: r.right, bottom: r.bottom, room: 140 * Number(getComputedStyle(convo).getPropertyValue("--z")) });
})()`

// bare is the first column of the room, counted from the left, in which nothing but the dark behind it shows, or -1.
func (p *chatTab) bare() int {
	p.t.Helper()
	var at struct{ Left, Top, Right, Bottom, Room float64 }
	if err := json.Unmarshal([]byte(p.eval("where the room is", jsRoom)), &at); err != nil {
		p.t.Fatal(err)
	}
	pic, err := png.Decode(bytes.NewReader(chatRun(p, "the screen", chromedp.CaptureScreenshot())))
	if err != nil {
		p.t.Fatal(err)
	}
	dark := color.RGBA{12, 8, 24, 255} // .transcript in messenger.css
	top := max(at.Top, at.Bottom-at.Room)
column:
	for x := int(at.Left) + 1; x < int(at.Right)-1; x++ {
		for y := int(top) + 2; y < int(at.Bottom)-1; y += 3 {
			if color.RGBAModel.Convert(pic.At(x, y)) != dark {
				continue column
			}
		}
		return x - int(at.Left)
	}
	return -1
}

// TestMessengerRoomFills: the wall and the floor of every assistant's room go on to the right edge of the
// conversation, however wide the window is, on a low screen and on a high one, maximized too.
func TestMessengerRoomFills(t *testing.T) {
	skipWithoutBrowser(t)
	s := startChatSite(t)
	p := newChatTab(t, chatViewport{name: "room", width: 1568, height: 593, scale: 1})
	p.open(s.origin + "/messenger")
	p.wait("the rooms", `document.readyState === "complete" && !document.querySelector("#group-contact-item").hidden`, 15*time.Second)
	for _, maxed := range []bool{false, true} { // a maximized chat window is wider at the same size of the screen
		if maxed {
			p.do("a window as wide as a laptop", chromedp.EmulateViewport(1366, 768))
			p.do("maximize the chat", chromedp.Click(chromedp.CSS(".window:has(.transcript) .tb-max")))
			p.wait("the maximized chat", `!!document.querySelector(".window.is-max .transcript")`, patience)
		}
		for _, size := range [][2]int64{{1024, 593}, {1024, 1300}, {1280, 720}, {1366, 768}, {1440, 900}, {1568, 593}, {1568, 1100}, {1920, 700}, {1920, 1080}, {2560, 700}, {2560, 1440}} {
			p.do("a window of another size", chromedp.EmulateViewport(size[0], size[1]))
			for _, who := range []string{"creative", "engineering", "coding", "research", "group"} {
				p.do("go to "+who, chromedp.Evaluate[chromedp.Void](fmt.Sprintf(`document.querySelector('.contact[data-preset="%s"]').click()`, who)))
				p.wait("the room of "+who, fmt.Sprintf(`!!document.querySelector('.convo[data-preset="%s"]:not([hidden]) > .hint:only-child')`, who), 5*time.Second)
				x := p.bare()
				for until := time.Now().Add(patience); x >= 0 && time.Now().Before(until); x = p.bare() { // its pictures may still be on the way
					pause(t.Context(), 100*time.Millisecond)
				}
				if x >= 0 {
					t.Fatalf("%d by %d, maximized %v, %s: the room ends %d px from its left edge", size[0], size[1], maxed, who, x)
				}
			}
		}
	}
	p.finish()
}

// TestMessengerRoomKeepsWords: a room that refuses a message leaves the words in the field, so whoever wrote them
// mends the name and sends them again.
func TestMessengerRoomKeepsWords(t *testing.T) {
	skipWithoutBrowser(t)
	s := startChatSite(t)
	p, _ := chatRoomTab(t, s, "keeps words")
	p.click("#room-new")
	p.wait("the room", `document.querySelector("#room-code-badge").textContent !== ""`, 10*time.Second)
	p.expect(chatAnyRoom+"/messages", http.StatusBadRequest)
	const field = `document.querySelector("#message").value`
	const refusals = `[...` + jsConvo + `.children].filter((e) => e.textContent.includes("We keep this name for our own team. Choose another one.")).length`
	p.typeInto("#room-handle", "Sysop")
	p.typeInto("#message", "the kettle is on")
	for i, button := range []string{"#send", "#ask-ai"} { // the second press sends the words that the first one left there
		p.click(button)
		p.wait("the refusal by "+button, refusals+` === `+strconv.Itoa(i+1), 10*time.Second)
		if got := p.eval("the field", field); got != "the kettle is on" {
			t.Fatalf("after a refusal by %s the field has %q", button, got)
		}
	}
	p.do("another name", chromedp.Evaluate[chromedp.Void](`document.querySelector("#room-handle").value = "Ada"`))
	p.click("#send")
	p.wait("the message in the room", field+` === "" && [...`+jsConvo+`.querySelectorAll(".line")].some((l) => l.textContent.endsWith(": the kettle is on"))`, 10*time.Second)
	p.finish()
}
