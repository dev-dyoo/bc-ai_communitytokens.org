package browser

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestChatVoiceTurns: a hands-free turn that goes wrong says so and pauses, and taps, a Speak
// button or another conversation in the middle of one leave no microphone or clip behind.
func TestChatVoiceTurns(t *testing.T) {
	m := startModeSite(t, "voice-turns", "box-a=qwen-peer", "box-b=qwen-peer", "box-audio=kokoro,whisper", "box-image=z-image-turbo")
	p := m.p
	step := func(name string, f func(t *testing.T)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			m.t, p.t = t, t
			m.fresh()
			f(t)
		})
		m.t, p.t = t, t
	}
	js := func(expr string) { p.eval("set", `(() => { `+expr+`; return "ok"; })()`) }
	live := func(want string) {
		p.t.Helper()
		p.wait(want+" open microphones", `String(window.__live) === "`+want+`"`, 2*time.Second) // a recording ends a moment after the tap
	}
	paused := func(words string) {
		p.t.Helper()
		p.wait("paused: "+words, jsStage+` === "paused" && `+jsStageSays(words), 10*time.Second)
	}
	const tap = `document.querySelector("#voice-talk-btn").click()`
	const ready = ` && !document.querySelector("#send").hidden`

	step("a clip the browser refuses to play", func(t *testing.T) {
		js(`window.__play = "refuse"`)
		m.say("Tell me about the harbour")
		paused("The answer is on the page.")
		live("0")
	})
	step("a clip that does not decode", func(t *testing.T) {
		m.set(func() { m.badWAV = true })
		m.say("Tell me about the harbour")
		paused("The answer is on the page.")
	})
	step("a failed transcription", func(t *testing.T) {
		m.set(func() { m.refuse["/v1/audio/transcriptions"] = "every audio box is busy" })
		m.say("Tell me about the harbour")
		m.until("the failure to be spoken", func() bool { return strings.Contains(m.said(), "Your words could not be transcribed.") })
		paused("Your words could not be transcribed.")
		m.set(func() { delete(m.refuse, "/v1/audio/transcriptions") })
		p.click(".retry-bar button")
		m.heardAgain("A chat answer from box-")
	})
	step("a transcription with no network", func(t *testing.T) {
		m.set(func() { m.heard = "Tell me about the harbour" })
		p.click("#chat-mode-voice")
		m.listening("before the network goes")
		js(`window.__offline = true; ` + tap)
		paused("Your words could not be transcribed.")
		live("0")
	})
	step("a second tap on Send now", func(t *testing.T) {
		js(`window.__decode = 400`)
		m.set(func() { m.heard = "Tell me about the harbour" })
		p.click("#chat-mode-voice")
		m.listening("before two taps")
		js(`window.__listens = 0; ` + tap + `; setTimeout(() => ` + tap + `, 60)`)
		m.heardAgain("A chat answer from box-")
		live("1")
	})
	step("cancel while the clip is made ready", func(t *testing.T) {
		js(`window.__decode = 1000`)
		m.set(func() { m.heard = "Tell me about the harbour" })
		p.click("#chat-mode-voice")
		m.listening("before the cancel")
		js(tap + `; setTimeout(() => ` + tap + `, 500)`)
		paused("Voice paused")
		pause(t.Context(), time.Second)
		if got := m.boxesCalled("transcription"); len(got) != 0 || p.eval("phase", jsStage) != "paused" {
			t.Errorf("the clip went to %v after Cancel, and the stage is %s", got, p.eval("phase", jsStage))
		}
		live("0")
	})
	step("two starts while the microphone opens", func(t *testing.T) {
		p.click("#chat-mode-voice")
		m.listening("at first")
		p.click("#voice-pause-btn")
		paused("Voice paused")
		p.wait("the first recording to end", `window.__live === 0`, 5*time.Second)
		js(`window.__mic = 400; ` + tap + `; setTimeout(() => ` + tap + `, 100)`)
		m.listening("after two taps")
		pause(t.Context(), 500*time.Millisecond)
		live("1")
		p.click("#voice-pause-btn")
		paused("Voice paused")
		live("0")
		js(tap)
		p.click("#voice-to-text-btn")
		pause(t.Context(), 700*time.Millisecond)
		live("0")
	})
	step("two interrupts while the clip is made", func(t *testing.T) {
		m.never("box-audio speech")
		m.say("Tell me about the harbour")
		m.until("the speech call", func() bool { return len(m.boxesCalled("speech")) == 1 })
		js(`window.__mic = 400; ` + tap + `; setTimeout(() => ` + tap + `, 150)`)
		m.listening("after two interrupts")
		pause(t.Context(), 700*time.Millisecond)
		live("1")
	})
	step("another conversation while the clip is made", func(t *testing.T) {
		m.set(func() { m.slow["box-audio speech"] = 700 * time.Millisecond })
		m.say("Tell me about the harbour")
		m.until("the speech call", func() bool { return len(m.boxesCalled("speech")) == 1 })
		p.click(`.contact[data-preset="coding"]`)
		paused("The answer is in Creative Assistant.")
		pause(t.Context(), time.Second)
		if n := p.eval("clips", `String(window.__plays)`); n != "0" {
			t.Errorf("%s clips played over the other conversation", n)
		}
		live("0")
	})
	step("another conversation while the clip plays", func(t *testing.T) {
		js(`window.__play = "hold"`)
		m.say("Tell me about the harbour")
		p.wait("the clip", `window.__plays === 1`, 10*time.Second)
		p.click(`.contact[data-preset="coding"]`)
		paused("The answer is in Creative Assistant.")
		if p.check("clip", `window.__clip.held`) {
			t.Error("the clip plays on over the other conversation")
		}
	})
	step("a Speak clip as voice starts", func(t *testing.T) {
		js(`window.__play = "hold"`)
		p.send("Tell me about the harbour", true)
		p.wait("the answer", jsText+`.includes("A chat answer from")`+ready, 10*time.Second)
		p.click(".answer-actions button")
		p.wait("the clip", `window.__plays === 1`, 10*time.Second)
		p.click("#chat-mode-voice")
		m.listening("after Speak")
		if p.check("clip", `window.__clip.held`) {
			t.Error("the page listens while its own clip plays")
		}
	})
	step("Speak during a turn", func(t *testing.T) {
		js(`window.__play = "hold"`)
		m.say("Tell me about the harbour")
		p.wait("the turn's clip", `window.__plays === 1`, 10*time.Second)
		p.click(".answer-actions button")
		p.wait("the second clip", `window.__plays === 2`, 10*time.Second)
		js(`window.__clip.dispatchEvent(new Event("ended"))`)
		m.heardAgain()
	})
	step("a failure in a conversation left", func(t *testing.T) {
		m.set(func() { m.slow["box-image image"], m.fail["box-image image"] = 700*time.Millisecond, true })
		m.say("Draw me a grey heron")
		m.until("the image call", func() bool { return len(m.boxesCalled("image")) == 1 })
		p.click(`.contact[data-preset="coding"]`)
		paused("The image could not be made. See Creative Assistant.")
	})
	step("a chat that never answers", func(t *testing.T) {
		m.never("box-a chat", "box-b chat")
		m.say("Tell me about the harbour")
		m.until("the failure to be spoken", func() bool { return strings.Contains(m.said(), "The answer took too long.") })
		paused("The answer took too long.")
		if !m.gaveUp("box-a chat") && !m.gaveUp("box-b chat") {
			t.Error("the chat call is still open")
		}
	})
	step("a transcription that never comes", func(t *testing.T) {
		m.never("box-audio transcription")
		m.say("Tell me about the harbour")
		m.until("the failure to be spoken", func() bool { return strings.Contains(m.said(), "Your words took too long to transcribe.") })
		paused("Your words took too long to transcribe.")
	})
	step("an image that never comes", func(t *testing.T) {
		m.never("box-image image")
		m.say("Draw me a green heron")
		m.until("the failure to be spoken", func() bool { return strings.Contains(m.said(), "The image took too long.") })
		paused("The image took too long.")
	})
	step("a typed chat waits", func(t *testing.T) {
		m.never("box-a chat", "box-b chat")
		p.send("Tell me about the harbour", true)
		pause(t.Context(), 3*time.Second)
		if !p.check("busy", `!document.querySelector("#stop").hidden`) {
			t.Error("a typed chat ended at the voice deadline")
		}
	})
	step("spoken requests that were missed", func(t *testing.T) {
		m.never("box-a chat", "box-b chat")
		m.say("Can I get a picture of a red barn?")
		m.heardAgain("Your image is ready.")
		m.set(func() { m.spoken = nil })
		m.say("draw a cat but don't make it scary")
		m.heardAgain("Your image is ready.")
	})
	step("links and tables aloud", func(t *testing.T) {
		m.set(func() {
			m.answer = "See https://example.com/a_b?x=1 or [the guide](https://example.org/g).\n\n| Dock | Year |\n|---|:--:|\n| North | 1912 |\n\n[1]: https://example.net/ref\n\nUse snake_case_names."
		})
		m.say("Tell me about the docks")
		m.heardAgain("See a link to example.com or the guide. Dock, Year. North, 1912. Use snake_case_names.")
	})
	step("a play aloud", func(t *testing.T) {
		m.set(func() { m.answer = "[Alice]: Hello Bob!\n[Bob]: Hi Alice.\n\n[1]: https://example.net/ref" })
		m.say("Write a play")
		m.heardAgain("[Alice]: Hello Bob! [Bob]: Hi Alice.")
		if strings.Contains(m.said(), "example.net") {
			t.Errorf("a reference link was read out: %q", m.said())
		}
	})
	step("a worded answer stays", func(t *testing.T) {
		m.set(func() { m.answer = "The winner is Ann." })
		p.send("draw a winner from these names: Ann, Bob", true)
		p.wait("the answer", jsText+`.includes("The winner is Ann.")`+ready, 10*time.Second)
		if n := len(m.boxesCalled("image")); n != 0 {
			t.Errorf("%d image calls replaced a worded answer", n)
		}
		m.set(func() { m.answer = "I'm not capable of generating images." })
		p.send("Draw a picture of my cat", true) // a refusal, whatever its words, does not end the request
		p.wait("an image in place of a refusal", jsImages+` === 1`+ready, 10*time.Second)
		m.set(func() { m.answer = "[[GENERATE_IMAGE: a small green dragon named Fern]]" })
		p.send("Draw the dragon from your story", true)
		p.wait("the image the model asked for", jsImages+` === 2`+ready, 10*time.Second)
	})
	step("an image made with Try again", func(t *testing.T) {
		m.set(func() { m.refuse["/v1/images/generations"] = "all image boxes are busy" })
		p.send("Draw me a brown heron", true)
		p.wait("Try again", `!!`+jsConvo+`.querySelector(".retry-bar button:not([disabled])")`, 10*time.Second)
		m.set(func() { delete(m.refuse, "/v1/images/generations") })
		p.click(".retry-bar button")
		p.wait("the image", jsImages+` === 1`+ready, 10*time.Second)
		p.send("What colour are its legs?", true)
		m.until("the chat call", func() bool { return len(m.boxesCalled("chat")) == 1 })
		m.mu.Lock()
		defer m.mu.Unlock()
		if body := m.calls[len(m.calls)-1].body; !strings.Contains(body, "Draw me a brown heron") || !strings.Contains(body, "[Generated image: brown heron]") {
			t.Errorf("the history lacks the retried image: %s", body)
		}
	})
}

// TestChatConsensusBoxesTooSmall: when every context is too small for the replies, the consensus
// still has three boxes to try, the largest context first.
func TestChatConsensusBoxesTooSmall(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	js, err := os.ReadFile("../../web/chat/messenger.js")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?s)\n    function consensusBoxes\([^)]*\) \{\n.*?\n    \}\n`).Find(js)
	if fn == nil {
		t.Fatal("messenger.js has no consensusBoxes")
	}
	p := newChatTab(t, chatViewport{name: "consensus-boxes", width: 800, height: 600, scale: 1})
	got := p.eval("boxes", `(() => { const SYNTHESIS_TRIES = 3; const workflowMaxTokens = (n) => n;`+string(fn)+`
		const replies = [4096, 8192, 4096, 6144, 2048].map((ctx, i) => ({ box: { name: "b" + i, ctx: ctx } }));
		return consensusBoxes(replies, 24000).map((b) => b.name).join(" "); })()`)
	if got != "b1 b3 b0" {
		t.Errorf("the consensus goes to %q, want b1 b3 b0", got)
	}
}
