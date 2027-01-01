package gateway

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// availWith is availOf with the hours the producer set.
func availWith(state, spec, zone string) *proto.Avail {
	v := availOf(state, "", time.Time{})
	v.Schedule = &proto.ScheduleInfo{Spec: spec, Zone: zone}
	return v
}

// wantCard checks the schedule of box on its card and in the list, as JSON ("null" for none), its
// status and its first model.
func (e *gwEnv) wantCard(t *testing.T, what, box, schedule, status, model string) {
	t.Helper()
	type view struct {
		Name     string          `json:"name"`
		Status   string          `json:"status"`
		Schedule json.RawMessage `json:"schedule"`
		Models   []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	var one view
	var list []view
	e.do("GET", "/api/boxes/"+box, nil).want(t, 200).decode(t, &one)
	e.do("GET", "/api/boxes", nil).want(t, 200).decode(t, &list)
	seen := 0
	for _, v := range append(list, one) {
		if v.Name != box {
			continue
		}
		seen++
		if string(v.Schedule) != schedule || v.Status != status || len(v.Models) != 1 || v.Models[0].Name != model {
			t.Errorf("%s: schedule %s, %s, models %v; want %s, %s, %s", what, v.Schedule, v.Status, v.Models, schedule, status, model)
		}
	}
	if seen != 2 {
		t.Errorf("%s: %d views of %s, want its card and its place in the list", what, seen, box)
	}
}

// TestAvailSchedule (#229): the hours an avail frame carries reach the box's public card at once and
// stay on it, whatever its other frames bring, until the agent gives others or none.
func TestAvailSchedule(t *testing.T) {
	t.Parallel()
	const (
		model   = "qwen4:35b-a3b"
		nights  = `{"spec":"Mo-Fr 18:00-08:00","zone":"America/Edmonton"}`
		weekend = `{"spec":"Sa,Su 00:00-24:00","zone":"-07:00"}`
	)
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	card := testCard("host")
	card.Schedule = &proto.ScheduleInfo{Spec: "hours the card claims", Zone: "Mars"} // the card's own never counts
	en := e.enroll("box-one", card, "")
	e.wantCard(t, "enrolled", "box-one", "null", "offline", model)

	a := e.connectAvail("box-one", en.token, true, &card, availWith(proto.StatePaused, "mo-fr 18:00-08:00", "America/Edmonton"))
	e.wantCard(t, "the first hello", "box-one", nights, "paused", model)

	// Within CardEvery of the hello, which would drop a card.
	a.send(proto.Frame{T: "avail", Avail: availWith(proto.StateServing, "Sa,Su 00:00-24:00", "-07:00")})
	a.settled(e.env, "box-one")
	e.wantCard(t, "changed hours", "box-one", weekend, "online", model)

	fc.set(fc.Now().Add(e.hub.CardEvery + time.Second))
	other := card
	other.Models = []proto.Model{{Name: "llama3.2:3b"}}
	a.send(proto.Frame{T: "hello", Card: &other})
	a.settled(e.env, "box-one")
	e.wantCard(t, "a rescan's hello", "box-one", weekend, "online", "llama3.2:3b")

	_ = a.ws.CloseNow()
	waitFor(t, "box-one offline", func() bool { return !e.hub.Online("box-one") })
	e.wantCard(t, "offline", "box-one", weekend, "offline", "llama3.2:3b")

	a = e.connectAvail("box-one", en.token, true, &card, availWith(proto.StateServing, "Mo-Fr 18:00-08:00", "America/Edmonton"))
	e.wantCard(t, "connected again", "box-one", nights, "online", model)
	a.avail(proto.StateServing, "", time.Time{})
	a.settled(e.env, "box-one")
	e.wantCard(t, "an avail with none", "box-one", "null", "online", model)

	for _, tc := range []struct{ name, spec, zone string }{
		{"hours that do not read", "Mo-Fr evenings", "America/Edmonton"},
		{"always", "24/7", "America/Edmonton"},
		{"a week with no gap", "00:00-24:00", "America/Edmonton"},
		{"no zone", "22:00-07:00", ""},
		{"a zone with markup", "22:00-07:00", "<b>Mars</b>"},
		{"a zone on two lines", "22:00-07:00", "UTC\n"},
		{"a long zone", "22:00-07:00", strings.Repeat("a", 65)},
		{"a zone nobody has", "22:00-07:00", "Mars/Olympus"},
		{"words in the form of a zone", "22:00-07:00", "call_me_at_555-0100"},
		{"the gateway's own zone", "22:00-07:00", "Local"},
		{"an offset past the last zone", "22:00-07:00", "+15:00"},
		{"an offset with 60 minutes", "22:00-07:00", "-07:60"},
		{"an offset with no minutes", "22:00-07:00", "-07"},
		{"an offset and more", "22:00-07:00", "-07:00/x"},
	} {
		a.send(proto.Frame{T: "avail", Avail: availWith(proto.StateServing, "Mo-Fr 18:00-08:00", "America/Edmonton")})
		a.send(proto.Frame{T: "avail", Avail: availWith(proto.StatePaused, tc.spec, tc.zone)})
		a.settled(e.env, "box-one")
		e.wantCard(t, tc.name, "box-one", "null", "paused", model)
		fc.set(fc.Now().Add(time.Minute)) // clear of the limit on avail frames
	}

	for _, zone := range []string{"UTC", "Etc/GMT+7", "America/Argentina/Buenos_Aires", "America/Port-au-Prince", "+00:00", "+05:45", "+14:00", "-09:30"} {
		a.send(proto.Frame{T: "avail", Avail: availWith(proto.StateServing, "22:00-07:00", zone)})
		a.settled(e.env, "box-one")
		e.wantCard(t, "the zone "+zone, "box-one", `{"spec":"22:00-07:00","zone":"`+zone+`"}`, "online", model)
		fc.set(fc.Now().Add(time.Minute))
	}

	_ = a.ws.CloseNow()
	waitFor(t, "box-one offline", func() bool { return !e.hub.Online("box-one") })
	e.connectAvail("box-one", en.token, true, &card, availWith(proto.StateServing, "22:00-07:00", "UTC"))
	e.connectCard("box-one", en.token, true, &card)
	e.wantCard(t, "an older agent's hello", "box-one", "null", "online", model)
}
