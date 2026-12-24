package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/store"
)

// TestGatewaysShowTheHubsPlace: the place the hub's steward declares with admin gateway-place is the
// place ct-agent gateways gives for the hub's own entry, for a person and in --json. Before one is
// declared, and after --clear, the entry has none.
func TestGatewaysShowTheHubsPlace(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	hub := gateway.NewHub(t.Context(), st, time.Now)
	proxy := gateway.NewProxy(hub)
	proxy.Domain = "localhost" // a local name ct-agent takes for this computer
	gw := gateway.NewGateway(hub, proxy)
	srv := httptest.NewServer(gw)
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
		_ = st.Close()
	})
	if err := gw.SetOrigin(strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)); err != nil {
		t.Fatal(err)
	}
	list := func() (event.Gateway, string) {
		t.Helper()
		var js, text bytes.Buffer
		for _, env := range []agent.Env{{Hub: srv.URL, Out: io.Discard, Events: event.NewWriter(&js)}, {Hub: srv.URL, Out: &text}} {
			if err := agent.Gateways(t.Context(), env); err != nil {
				t.Fatal(err)
			}
		}
		var rep event.Gateways
		if err := json.Unmarshal(js.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if len(rep.Gateways) != 1 || rep.Gateways[0].ID != "self" {
			t.Fatalf("the list is %s", js.String())
		}
		return rep.Gateways[0], text.String()
	}
	place := func(args ...string) {
		t.Helper()
		if err := gateway.Admin(t.Context(), st, append([]string{"gateway-place"}, args...), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	none := func(when string) {
		t.Helper()
		if g, text := list(); g.Location != "" || !strings.Contains(text, "self (the hub)\n  Vancouver Community Gateway\n") {
			t.Errorf("%s the hub's place is %q in\n%s", when, g.Location, text)
		}
	}
	none("before it is declared")
	place("Vancouver, BC", "49.28", "-123.12")
	if g, text := list(); g.Location != "Vancouver, BC" || !strings.Contains(text, "self (the hub)\n  Vancouver Community Gateway, Vancouver, BC\n") {
		t.Errorf("the hub's place is %q in\n%s", g.Location, text)
	}
	place("--clear")
	none("after --clear")
}
