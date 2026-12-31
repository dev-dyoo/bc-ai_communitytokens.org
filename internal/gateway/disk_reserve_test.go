package gateway

import (
	"errors"
	"net/http"
	"testing"
)

// TestDiskReserve (ADR 0110): with little space left, the gateway takes no page, no entry and no
// enrollment and says so, while keys, the ledger, admin commands and published pages go on.
func TestDiskReserve(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	free, reads := int64(1<<40), 0
	e := newGatewayEnv(t, fc, func(g *Gateway) {
		g.ShowcaseEntries = true
		g.disk.read = func() (int64, int64, error) { reads++; return free, 20 << 30, nil }
	})
	sev := e.enroll("sev", testCard("sev"), "")
	e.publish(sev.ownerKey, "sev-one", 100).want(t, http.StatusOK)
	invite := e.invite()
	var s startJSON
	e.start(invite, "den", "").want(t, http.StatusOK).decode(t, &s)

	free = 2<<30 - 1
	fc.Advance(diskEvery)
	reads = 0
	const says = "this gateway is short of disk space"
	card := testCard("den")
	e.publish(sev.ownerKey, "sev-two", 100).wantError(t, http.StatusInsufficientStorage, says)
	e.start(invite, "den", "").wantError(t, http.StatusInsufficientStorage, says)
	e.redeem(s.Code, &card).wantError(t, http.StatusInsufficientStorage, says)
	var k struct {
		Key string `json:"key"`
	}
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, http.StatusOK).decode(t, &k)
	e.do("POST", "/api/showcase/entries", map[string]any{"kind": "game"}, "Authorization", "Bearer "+k.Key).wantError(t, http.StatusInsufficientStorage, says)
	if reads != 1 {
		t.Errorf("the free space was read %d times in one moment, want once", reads)
	}
	e.do("GET", "/api/showcase/sev-one/preview", nil).want(t, http.StatusOK)
	e.insertUsage("sev", "key", 200, nil, nil)
	e.mustAdmin("pause-keys", "on")
	e.connectCard("sev", sev.token, true, new(testCard("sev")))

	free = 2 << 30
	fc.Advance(diskEvery)
	e.redeem(s.Code, &card).want(t, http.StatusOK)
	e.publish(sev.ownerKey, "sev-two", 100).want(t, http.StatusOK)

	e.gw.disk.read = func() (int64, int64, error) { return 0, 0, errors.New("no such volume") }
	fc.Advance(diskEvery)
	e.publish(sev.ownerKey, "sev-two", 100).want(t, http.StatusOK) // nobody knows, so the write is tried
}

func TestDiskReserveFollowsTheVolume(t *testing.T) {
	t.Parallel()
	for size, want := range map[int64]int64{20 << 30: 2 << 30, 500 << 30: 2 << 30, 8 << 30: 8 << 30 / 10, 0: 0} {
		if got := diskReserve(size); got != want {
			t.Errorf("diskReserve(%d) = %d, want %d", size, got, want)
		}
	}
}
