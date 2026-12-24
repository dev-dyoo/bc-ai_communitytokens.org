package gateway

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// changeView is the state on a card or a /_/status. Next stays nil when the field is missing.
type changeView struct {
	Name   string           `json:"name"`
	Status string           `json:"status"`
	Next   *json.RawMessage `json:"next_change"`
}

// until reads next_change: ok is false when the field is missing, and at is nil when it is null.
func (v changeView) until(t *testing.T, raw []byte) (at *time.Time, ok bool) {
	t.Helper()
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok = keys["next_change"]; ok {
		if err := json.Unmarshal(keys["next_change"], &at); err != nil {
			t.Fatal(err)
		}
	}
	return at, ok
}

// TestPausedCard (#229): a paused box's card, in the list and alone, and its /_/status say paused and
// when it is back. It was last seen now, since it is connected. The list puts it after the boxes that
// serve.
func TestPausedCard(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.Chat = echoChat })
	card := testCard("host")
	paused := e.online("a-paused", card)
	e.enroll("b-away", card, "")
	serving := e.online("c-serving", card)

	want := func(what, box, status string, next *time.Time) {
		t.Helper()
		var list []json.RawMessage
		e.do("GET", "/api/boxes", nil).want(t, 200).decode(t, &list)
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/_/status", nil)
		r.Host = box + ".communitytokens.org"
		views := [][]byte{e.do("GET", "/api/boxes/"+box, nil).want(t, 200).body, e.serve(r).want(t, 200).body}
		for _, raw := range list {
			views = append(views, raw)
		}
		found := 0
		for i, raw := range views {
			var v changeView
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			if v.Name != box {
				continue
			}
			found++
			at, ok := v.until(t, raw)
			if v.Status != status || !ok || (at == nil) != (next == nil) || next != nil && !at.Equal(*next) {
				t.Errorf("%s, view %d (card, status, list): %s until %v (field there: %v), want %s until %v", what, i, v.Status, at, ok, status, next)
			}
		}
		if found != 3 {
			t.Errorf("%s: %d views of %s, want its card, its status and its place in the list", what, found, box)
		}
	}

	until := fc.Now().Add(time.Hour).UTC()
	paused.avail(proto.StatePaused, proto.ReasonDrain, until)
	e.waitState("a-paused", "paused")
	want("paused for an hour", "a-paused", "paused", &until)
	want("not connected", "b-away", "offline", nil)
	want("serving, with no change known", "c-serving", "online", nil)
	serving.avail(proto.StateServing, "", until)
	serving.settled(e.env, "c-serving")
	want("serving for an hour", "c-serving", "online", &until)

	paused.settled(e.env, "a-paused") // moves the clock and is heard from then
	var c cardJSON
	e.do("GET", "/api/boxes/a-paused", nil).want(t, 200).decode(t, &c)
	if c.LastSeen == nil || !c.LastSeen.Equal(fc.Now()) {
		t.Errorf("last seen %v while paused, want the last frame's time, %v", c.LastSeen, fc.Now())
	}
	fc.set(until.Add(time.Second))
	want("past the time it gave", "a-paused", "paused", nil)

	var list []cardJSON
	e.do("GET", "/api/boxes", nil).want(t, 200).decode(t, &list)
	names := []string{}
	for _, c := range list {
		names = append(names, c.Name)
	}
	if got := fmt.Sprint(names); got != "[c-serving a-paused b-away]" {
		t.Errorf("the list reads %s, want the serving box first", got)
	}
}

// TestPausedCounts (#229): the network's figures count what is shared now, so a paused box is in none
// of them but the totals and its own count.
func TestPausedCounts(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	e.online("box-one", cardWith("host-one", 48, 40, "llama3.2:3b"))
	images := cardWith("host-two", 48, 40, "z-image-turbo")
	images.Capabilities = []string{proto.CapImages}
	two := e.online("box-two", images)
	figures := func() string {
		t.Helper()
		var s struct {
			Online int  `json:"boxes_online"`
			Paused *int `json:"boxes_paused"`
			Total  int  `json:"boxes_total"`
			Memory int  `json:"memory_gb_shared"`
			All    int  `json:"memory_gb_total"`
			GPUs   int  `json:"gpus_shared"`
			Models int  `json:"models_shared"`
		}
		e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
		if s.Paused == nil {
			t.Error("/api/stats has no boxes_paused")
			s.Paused = new(int)
		}
		self, err := e.gw.selfConstellationView(t.Context(), fc.Now())
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("stats %d online, %d paused of %d, %d of %d GB, %d GPUs, %d models; map %d of %d, %v; supply %d images",
			s.Online, *s.Paused, s.Total, s.Memory, s.All, s.GPUs, s.Models, self.OnlineBoxes, self.TotalBoxes, self.Models,
			e.gw.fleetSupply(t.Context())[proto.CapImages])
	}
	if got, want := figures(), "stats 2 online, 0 paused of 2, 96 of 96 GB, 2 GPUs, 2 models; map 2 of 2, [llama3.2:3b z-image-turbo]; supply 1 images"; got != want {
		t.Errorf("both serving:\n got %s\nwant %s", got, want)
	}
	two.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	e.waitState("box-two", "paused")
	fc.set(fc.Now().Add(time.Minute)) // past statsTTL
	if got, want := figures(), "stats 1 online, 1 paused of 2, 48 of 96 GB, 1 GPUs, 1 models; map 1 of 2, [llama3.2:3b]; supply 0 images"; got != want {
		t.Errorf("one paused:\n got %s\nwant %s", got, want)
	}
}

// TestMCPPausedBoxes (#229): ct_list_boxes knows paused as a status of its own.
func TestMCPPausedBoxes(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := testCard("host")
	e.online("a-paused", card).avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	e.waitState("a-paused", "paused")
	e.enroll("b-away", card, "")
	e.online("c-serving", card)
	for status, want := range map[string]string{
		"paused": "[a-paused]", "online": "[c-serving]", "offline": "[b-away]", "all": "[c-serving a-paused b-away]",
	} {
		var res struct {
			IsError    bool `json:"isError"`
			Structured struct {
				Boxes []cardJSON `json:"boxes"`
			} `json:"structuredContent"`
		}
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ct_list_boxes","arguments":{"status":"` + status + `"}}}`
		raw := mcpPost(t, e, body)
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, c := range res.Structured.Boxes {
			names = append(names, c.Name)
		}
		if got := fmt.Sprint(names); res.IsError || got != want {
			t.Errorf("status %q: %s (error: %v), want %s", status, got, res.IsError, want)
		}
	}
}
