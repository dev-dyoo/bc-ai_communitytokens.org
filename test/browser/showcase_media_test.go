package browser

// A published page with sound, served by the gateway itself in headless Chrome (ADR 0064): media
// embedded in the page loads and plays when the visitor asks. Media from an address, scripts and
// autoplay stay off.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestShowcaseMedia ./test/browser/

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/store"
)

// quietWAV is a WAV file of silence: 8000 samples a second, 8 bits, one channel.
func quietWAV(t *testing.T, seconds int) string {
	t.Helper()
	const rate = 8000
	n := uint32(rate * seconds) //nolint:gosec // a few seconds of samples fit
	var b bytes.Buffer
	b.WriteString("RIFF")
	for _, v := range []any{36 + n, []byte("WAVEfmt "), uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate), uint16(1), uint16(8), []byte("data"), n} {
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	b.Write(bytes.Repeat([]byte{128}, int(n)))
	return "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

// settles asks the page for js until it is true, for at most 10 s. The asking is done from here: a page
// whose scripts are off runs no timers, which tab.wait needs.
func settles(p *tab, what, js string) {
	p.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !eval[bool](p, what, js); pause(p.t.Context(), 100*time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatalf("waited 10 s for: %s", what)
		}
	}
}

func TestShowcaseMedia(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	var outside atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		outside.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(other.Close)

	s := startSite(t)
	wav := quietWAV(t, 3)
	page := `<!doctype html><html><body>
<audio id="inside" controls style="position:fixed;z-index:9;left:0;top:0;width:400px;height:54px" src="` + wav + `"></audio>
<audio id="eager" autoplay muted src="` + wav + `"></audio>
<audio id="outside" preload="auto" src="` + other.URL + `/a.wav"></audio>
<video id="outside-video" preload="auto" src="` + other.URL + `/v.mp4" poster="` + other.URL + `/p.png"></video>
<script>document.body.dataset.ran = "yes"</script></body></html>`
	if err := s.st.UpsertShowcase(t.Context(), store.Showcase{ID: "sound-story", OwnerID: "box:sev", OwnerBox: "sev", Title: "Sound", HTML: page, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	p := newTab(t, viewport{name: "showcase-media", width: 800, height: 600, scale: 1})
	p.do("open the preview", chromedp.Navigate(s.origin+"/api/showcase/sound-story/preview"))
	settles(p, "the embedded sound loads", `document.querySelector("#inside").readyState >= 1 && Math.round(document.querySelector("#inside").duration) === 3`)
	settles(p, "the outside sound is refused", `document.querySelector("#outside").error !== null || document.querySelector("#outside").networkState === 3`)
	settles(p, "the second embedded sound loads", `document.querySelector("#eager").readyState >= 3`)
	pause(t.Context(), 300*time.Millisecond) // muted, it would start at once on a page outside the sandbox
	if eval[bool](p, "autoplay", `!document.querySelector("#eager").paused`) {
		t.Error("a sound started by itself")
	}
	if ran := eval[string](p, "script", `document.body.dataset.ran || ""`); ran != "" {
		t.Error("the page's script ran")
	}

	p.do("press play", chromedp.MouseClickXY(28, 27)) // the browser's own play button, at the left of its controls
	settles(p, "the sound plays", `document.querySelector("#inside").currentTime > 0.1`)
	if n := outside.Load(); n != 0 {
		t.Errorf("the page reached another server %d times", n)
	}
}
