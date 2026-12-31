package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// wideCard is a card far past every bound: 3,000 models, long texts and one model whose name is too
// long to call it by.
func wideCard(host string) proto.Card {
	long := strings.Repeat("語", 5000)
	c := testCard(host)
	c.Hardware.Chip, c.Hardware.OS, c.Hardware.GPU, c.Engine.Name, c.Engine.Version = long, long, long, long, long
	c.Models = append(c.Models, proto.Model{Name: strings.Repeat("n", 201)},
		proto.Model{Name: "second", Parameters: long, Quantization: long, ContextLabel: long, ThinkSwitch: long,
			ThinkOff: json.RawMessage(`{"a":"` + strings.Repeat("b", 5000) + `"}`)})
	for i := range 3000 {
		c.Models = append(c.Models, proto.Model{Name: fmt.Sprintf("model-%04d", i), Parameters: "8B", Quantization: "Q4_K_M", ContextLength: 131072})
	}
	return c
}

// checkHeldCard checks a stored card that came from wideCard.
func checkHeldCard(t *testing.T, what, stored string) {
	t.Helper()
	if len(stored) > 64<<10 {
		t.Errorf("%s: the stored card has %d bytes, want at most 64 KiB", what, len(stored))
	}
	var c proto.Card
	if err := json.Unmarshal([]byte(stored), &c); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if n := len(c.Models); n < 100 || n > 256 || c.Models[0].Name != "qwen4:35b-a3b" || string(c.Models[0].ThinkOff) != `{"think":false}` ||
		c.Models[1].Name != "second" || c.Models[2].Name != "model-0000" {
		t.Errorf("%s: %d models, which start %+v; want the first ones up to 256, without the one nobody could call", what, n, c.Models[:min(n, 3)])
	}
	if got := []rune(c.Hardware.Chip); len(got) != 200 {
		t.Errorf("%s: the chip has %d characters, want 200", what, len(got))
	}
	if c.Models[1].ThinkOff != nil {
		t.Errorf("%s: %d bytes of think_off are kept", what, len(c.Models[1].ThinkOff))
	}
}

// TestCardIsHeldToItsBounds (ADR 0110): a card past the bounds is cut to them at redeem, in the hello
// that opens a connection and in a later one, and the box joins, stays online and serves.
func TestCardIsHeldToItsBounds(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	card := wideCard("den")
	en := e.enroll("den", card, "")
	b, err := e.st.GetBox(t.Context(), "den")
	if err != nil {
		t.Fatal(err)
	}
	checkHeldCard(t, "redeem", b.CardJSON)

	a := e.connectCard("den", en.token, true, &card)
	stored := func() string {
		b, err := e.st.GetBox(t.Context(), "den")
		if err != nil {
			t.Fatal(err)
		}
		return b.CardJSON
	}
	checkHeldCard(t, "the first hello", stored())
	if r := e.do("GET", "/api/boxes", nil).want(t, 200); len(r.body) > 80<<10 {
		t.Errorf("/api/boxes has %d bytes for one box", len(r.body))
	}

	e.clock.Advance(e.hub.CardEvery)
	card.Hostname = "den-later"
	a.send(proto.Frame{T: "hello", Card: &card})
	waitFor(t, "the later hello's card", func() bool { return strings.Contains(stored(), "den-later") })
	checkHeldCard(t, "a later hello", stored())
	if !e.hub.Serving("den") {
		t.Error("the box went offline over its card")
	}
}

// TestCardHoursTakeNoRoom (ADR 0110): the sharing hours come over the agent's connection, so hours on the
// card itself, whatever their size, leave the card its models at redeem and in a later hello.
func TestCardHoursTakeNoRoom(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	stored := func() proto.Card {
		t.Helper()
		b, err := e.st.GetBox(t.Context(), "den")
		if err != nil {
			t.Fatal(err)
		}
		var c proto.Card
		if err := json.Unmarshal([]byte(b.CardJSON), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	check := func(what string) {
		t.Helper()
		if c := stored(); len(c.Models) != 1 || c.Schedule != nil {
			t.Errorf("%s: %d models and the hours %v are stored, want 1 and none", what, len(c.Models), c.Schedule)
		}
	}
	card := testCard("den")
	card.Schedule = &proto.ScheduleInfo{Spec: strings.Repeat("x", maxCardJSON), Zone: "UTC"}
	en := e.enroll("den", card, "")
	check("redeem")

	a := e.connectCard("den", en.token, true, &card)
	check("the first hello")
	e.clock.Advance(e.hub.CardEvery)
	card.Hostname = "den-later"
	a.send(proto.Frame{T: "hello", Card: &card})
	waitFor(t, "the later hello's card", func() bool { return stored().Hostname == "den-later" })
	check("a later hello")
}

// TestLongModelNameIsRefused (ADR 0110): every route that takes a model refuses a name past 200
// characters in the same words, and writes no row.
func TestLongModelNameIsRefused(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	en := e.enroll("sev", testCard("sev"), "")
	e.connectCard("sev", en.token, true, new(testCard("sev")))
	tab := shareTab(t, e, en.ownerKey, true)
	long := strings.Repeat("é", 201)
	auth := []string{"Authorization", "Bearer " + en.ownerKey}
	for _, call := range []struct {
		path string
		box  string
	}{
		{"/v1/chat/completions", ""}, {"/v1/images/generations", ""}, {"/v1/audio/speech", ""}, {"/v1/videos", ""},
		{"/v1/chat/completions", "sev"}, {"/v1/images/generations", "sev"}, {"/v1/audio/speech", "sev"}, {"/v1/videos", "sev"},
		{"/api/browser-nodes/" + tab.id + "/v1/chat/completions", ""},
	} {
		body := map[string]any{"model": long, "messages": []map[string]string{{"role": "user", "content": "hi"}}, "prompt": "hi", "input": "hi"}
		b, _ := json.Marshal(body)
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.srv.URL+call.path, strings.NewReader(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "communitytokens.org"
		if call.box != "" {
			r.Host = call.box + ".communitytokens.org"
		}
		r.Header.Set("Authorization", auth[1])
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusBadRequest || got.Error.Message != "a model's name has at most 200 characters" {
			t.Errorf("%s %s: %d %.80q %v, want 400 and the bound", call.box, call.path, resp.StatusCode, got.Error.Message, err)
		}
	}
	for _, box := range []string{"sev", tab.id} {
		if rows, err := e.st.ListUsage(t.Context(), box); err != nil || len(rows) != 0 {
			t.Errorf("%s has %d rows, %v", box, len(rows), err)
		}
	}
}

// TestTabRowNamesItsOwnModel (ADR 0110): a shared tab has one model and answers every call with it. The
// call goes on whatever model it names, and the answer, its header and the ledger name the tab's own.
func TestTabRowNamesItsOwnModel(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	en := e.enroll("sev", testCard("sev"), "")
	tab := shareTab(t, e, en.ownerKey, true)
	got := make(chan apiResp, 1)
	go func() {
		got <- e.do("POST", "/api/browser-nodes/"+tab.id+"/v1/chat/completions",
			map[string]any{"model": "gpt-4o-mini", "messages": []map[string]string{{"role": "user", "content": "hi"}}}, "Authorization", "Bearer "+en.ownerKey)
	}()
	req := tab.next("req")
	tab.send(chunkFrame(req.ReqID, "hello"), doneFrame(req.ReqID))
	r := (<-got).want(t, http.StatusOK)
	var answer struct {
		Model string `json:"model"`
	}
	r.decode(t, &answer)
	if answer.Model != relayTabModel || r.hdr.Get("X-CT-Model") != relayTabModel {
		t.Errorf("the answer names %q and its header %q, want %s", answer.Model, r.hdr.Get("X-CT-Model"), relayTabModel)
	}
	rows, err := e.st.ListUsage(t.Context(), tab.id)
	if err != nil || len(rows) != 1 || rows[0].Model != relayTabModel {
		t.Errorf("rows %+v, %v, want one that names %s", rows, err, relayTabModel)
	}
}

// TestStewardInviteStarts (ADR 0110): a steward's invite starts as many enrollments as an owner's does,
// 10 in a minute and 40 in a day, and brings its computer afterwards.
func TestStewardInviteStarts(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	invite, other := e.invite(), e.invite()
	for i := range 40 {
		if i > 0 && i%10 == 0 {
			e.start(invite, "den", "").wantError(t, http.StatusTooManyRequests, "too many tries with this invite")
			e.clock.Advance(time.Minute + time.Second)
		}
		e.start(invite, "den", "").want(t, http.StatusOK)
	}
	e.clock.Advance(time.Minute + time.Second)
	e.start(invite, "den", "").wantError(t, http.StatusTooManyRequests, "too many tries with this invite")
	e.start(other, "den", "").want(t, http.StatusOK)
	e.clock.Advance(24 * time.Hour)
	var s startJSON
	e.start(invite, "den", "").want(t, http.StatusOK).decode(t, &s)
	card := testCard("den")
	e.redeem(s.Code, &card).want(t, http.StatusOK)
	e.confirm(s.Code, s.BrowserSecret).want(t, http.StatusOK)
}

// publish sends a page of size bytes to /api/showcase with key.
func (e *gwEnv) publish(key, slug string, size int) apiResp {
	e.t.Helper()
	return e.do("POST", "/api/showcase", map[string]string{"slug": slug, "title": "T", "html": strings.Repeat("A", size)}, "Authorization", "Bearer "+key)
}

// TestShowcasePagesHaveTotals (ADR 0110): the pages of one publisher and those of the gateway have
// totals that the steward sets. A refusal says how much room there is and what still goes.
func TestShowcasePagesHaveTotals(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	sev, apr := e.enroll("sev", testCard("sev"), ""), e.enroll("apr", testCard("apr"), "")
	wantText(t, "the totals before one is set", e.mustAdmin("showcase-page-room"),
		"showcase pages: 200 MiB for one publisher and 500 MiB for the gateway; 0 pages hold 0.0 MiB, and the publisher with the most 0.0 MiB\n")
	wantText(t, "new totals", e.mustAdmin("showcase-page-room", "2", "3"),
		"showcase pages: 2 MiB for one publisher and 3 MiB for the gateway; 0 pages hold 0.0 MiB, and the publisher with the most 0.0 MiB\n")
	const mib = 1 << 20
	next := func() { e.clock.Advance(showcaseMinGap) }
	e.publish(sev.ownerKey, "sev-one", mib+mib/2).want(t, http.StatusOK)
	next()
	e.publish(sev.ownerKey, "sev-two", mib).wantError(t, http.StatusInsufficientStorage,
		"your showcase pages may hold 2 MiB together, and this one would bring them past it")
	next()
	e.publish(sev.ownerKey, "sev-one", 2*mib).want(t, http.StatusOK)
	next()
	e.publish(apr.ownerKey, "apr-one", mib+1).wantError(t, http.StatusInsufficientStorage,
		"the showcase pages of this gateway may hold 3 MiB together, and this one would bring them past it")
	next()
	e.publish(apr.ownerKey, "apr-one", mib).want(t, http.StatusOK)
	next()
	e.publish(apr.ownerKey, "apr-one", mib/2).want(t, http.StatusOK)

	wantText(t, "the totals in use", e.mustAdmin("showcase-page-room"),
		"showcase pages: 2 MiB for one publisher and 3 MiB for the gateway; 2 pages hold 2.5 MiB, and the publisher with the most 2.0 MiB\n")
	for _, bad := range [][]string{{"0", "3"}, {"3", "2"}, {"2"}, {"2", "10241"}, {"two", "3"}, {"--clear", "3"}} {
		e.wantAdminError("showcase-page-room takes PUBLISHER_MIB from 1 and TOTAL_MIB from that to 10240, or --clear", append([]string{"showcase-page-room"}, bad...)...)
	}
	if got := e.mustAdmin("showcase-page-room", "--clear"); !strings.HasPrefix(got, "showcase pages: 200 MiB for one publisher and 500 MiB for the gateway;") {
		t.Errorf("after --clear: %s", got)
	}
}

// TestPageTotalsChangeTogether (ADR 0110): both totals change at once or neither does, and whoever reads
// them while they change gets two that belong together.
func TestPageTotalsChangeTogether(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	e.mustAdmin("showcase-page-room", "1", "1")
	desk, err := store.Open(t.Context(), e.dbPath) // the admin command's process has a connection of its own
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = desk.Close() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			n := []string{"2", "1"}[i%2]
			if err := runAdmin(t.Context(), desk, []string{"showcase-page-room", n, n}, io.Discard, e.hub.now); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for reading := true; reading; {
		select {
		case <-done:
			reading = false
		default:
		}
		room, err := showcaseRoom(t.Context(), e.st)
		if err != nil {
			t.Fatal(err)
		}
		if room.Publisher != room.Gateway {
			t.Errorf("a reader got %d MiB for a publisher and %d MiB for the gateway, which were never set together", room.Publisher>>20, room.Gateway>>20)
			break
		}
	}
	<-done

	e.exec(`CREATE TRIGGER refuse BEFORE INSERT ON settings WHEN NEW.name='` + settingPageRoomAll + `' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	e.wantAdminError("refused", "showcase-page-room", "3", "4")
	if got := e.mustAdmin("showcase-page-room"); !strings.HasPrefix(got, "showcase pages: 1 MiB for one publisher and 1 MiB for the gateway;") {
		t.Errorf("after a change that failed halfway: %s", got)
	}
}

// TestShowcasePageRemove: the steward takes a published page down by its id or by its address, and the
// other pages stay.
func TestShowcasePageRemove(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	sev := e.enroll("sev", testCard("sev"), "")
	for _, slug := range []string{"one", "two", "six", "ten"} {
		e.publish(sev.ownerKey, slug, 1<<19).want(t, http.StatusOK)
		e.clock.Advance(showcaseMinGap)
	}
	for ref, slug := range map[string]string{"one": "one", "https://communitytokens.org/api/showcase/two/preview?x=1#top": "two", "/api/showcase/six/download": "six"} {
		e.do("GET", "/api/showcase/"+slug+"/preview", nil).want(t, http.StatusOK)
		wantText(t, ref, e.mustAdmin("showcase-page-remove", ref),
			slug+" is gone, a page of 0.5 MiB by sev. Its publisher may publish again: disable-key stops a key\n")
		e.do("GET", "/api/showcase/"+slug+"/preview", nil).want(t, http.StatusNotFound)
		e.wantAdminError("no showcase page "+slug, "showcase-page-remove", ref)
	}
	e.do("GET", "/api/showcase/ten/preview", nil).want(t, http.StatusOK)
	e.wantAdminError("showcase-page-remove needs one argument", "showcase-page-remove")
	for _, bad := range []string{"/showcase/ten", "https://communitytokens.org/showcase/ten", "Ten%", "../ten"} {
		e.wantAdminError("is no showcase page: name its id, as GET /api/showcase lists it, or the address of its preview", "showcase-page-remove", bad)
	}
	if !strings.Contains(AdminUsage, "showcase-page-remove PAGE") || !strings.Contains(AdminUsage, "showcase-page-room") {
		t.Error("AdminUsage lacks a command for the showcase pages")
	}
}
