package gateway

import (
	"strings"
	"testing"
	"time"
)

// TestAdminGatewayName: admin gateway-name "TEXT" stores a name of 1 to 40 letters, digits, spaces,
// hyphens and apostrophes and prints it; anything else is refused with a message and leaves the
// setting as it was; --clear returns to the default. The usage lists the command.
func TestAdminGatewayName(t *testing.T) {
	e := newGatewayEnv(t, nil)
	if !strings.Contains(AdminUsage, "\n  gateway-name \"TEXT\" ") || !strings.Contains(AdminUsage, "gateway-name --clear") {
		t.Errorf("the usage lacks gateway-name:\n%s", AdminUsage)
	}
	for _, name := range []string{"Fraser Valley Community Gateway", "Surrey-North 2", "Sev's Gateway", strings.Repeat("a", 40), "A"} {
		if out := e.mustAdmin("gateway-name", name); out != "gateway name set to "+name+"\n" {
			t.Errorf("gateway-name %q printed %q", name, out)
		}
		if v, _ := e.st.Setting(t.Context(), "gateway_name"); v != name {
			t.Errorf("gateway-name %q stored %q", name, v)
		}
	}
	const kept = "Kept Gateway"
	e.mustAdmin("gateway-name", kept)
	for _, bad := range [][]string{{strings.Repeat("a", 41)}, {"<b>x</b>"}, {"a_b"}, {"a.b"}, {"a\tb"}, {"a\nb"}, {"x; y"}, {""}, {"   "}, {}, {"one", "two"}} {
		out, err := e.admin(append([]string{"gateway-name"}, bad...)...)
		if err == nil || out != "" || !strings.Contains(err.Error(), "gateway-name") {
			t.Errorf("gateway-name %q: %v, printed %q; want a refusal", bad, err, out)
		}
	}
	if v, _ := e.st.Setting(t.Context(), "gateway_name"); v != kept {
		t.Errorf("a refused gateway-name changed the setting to %q", v)
	}
	if out := e.mustAdmin("gateway-name", "--clear"); out != "gateway name setting cleared: the site shows the name serve was given, Vancouver Community Gateway unless --gateway-name says otherwise\n" {
		t.Errorf("--clear printed %q", out)
	}
	if v, _ := e.st.Setting(t.Context(), "gateway_name"); v != "" {
		t.Errorf("--clear left %q", v)
	}
}

// TestSiteGatewayName: /api/site and a box host's /_/site report gateway_name: the default until
// admin gateway-name sets one, read at most once in 2 seconds, the default again once cleared or
// when the table holds a name the checks refuse.
func TestSiteGatewayName(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	site := func() string {
		t.Helper()
		var v struct {
			GatewayName string `json:"gateway_name"`
		}
		e.do("GET", "/api/site", nil).want(t, 200).decode(t, &v)
		return v.GatewayName
	}
	if got := site(); got != "Vancouver Community Gateway" {
		t.Fatalf("unset: /api/site gave %q", got)
	}
	e.mustAdmin("gateway-name", "Fraser Valley Community Gateway")
	if got := site(); got != "Vancouver Community Gateway" {
		t.Errorf("read less than 2 s ago: %q", got)
	}
	fc.Advance(2 * time.Second)
	if got := site(); got != "Fraser Valley Community Gateway" {
		t.Errorf("set: /api/site gave %q", got)
	}
	e.mustAdmin("gateway-name", "--clear")
	fc.Advance(2 * time.Second)
	if got := site(); got != "Vancouver Community Gateway" {
		t.Errorf("cleared: %q", got)
	}
	if err := e.st.SetSetting(t.Context(), "gateway_name", "<script>"); err != nil {
		t.Fatal(err)
	}
	fc.Advance(2 * time.Second)
	if got := site(); got != "Vancouver Community Gateway" {
		t.Errorf("bad stored value: %q", got)
	}
}

// TestDefaultName: serve --gateway-name names the gateway until admin gateway-name does, and again
// once the setting is cleared. A name the setting's rules refuse is refused here too.
func TestDefaultName(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) {
		if err := g.SetDefaultName("Frankfurt Community Gateway"); err != nil {
			t.Fatal(err)
		}
	})
	name := func() string {
		t.Helper()
		fc.Advance(2 * time.Second)
		var v struct {
			GatewayName string `json:"gateway_name"`
		}
		e.do("GET", "/api/site", nil).want(t, 200).decode(t, &v)
		return v.GatewayName
	}
	if got := name(); got != "Frankfurt Community Gateway" {
		t.Errorf("unset: %q", got)
	}
	e.mustAdmin("gateway-name", "Main River Gateway")
	if got := name(); got != "Main River Gateway" {
		t.Errorf("set: %q", got)
	}
	e.mustAdmin("gateway-name", "--clear")
	if got := name(); got != "Frankfurt Community Gateway" {
		t.Errorf("cleared: %q", got)
	}
	for _, bad := range []string{"<b>", strings.Repeat("a", 41), " x"} {
		if err := e.gw.SetDefaultName(bad); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}
