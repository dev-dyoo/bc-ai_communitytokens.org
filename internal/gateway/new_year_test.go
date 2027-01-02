package gateway

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/web"
)

// TestHomeNewYear: the landing page greets the new year from midnight on 1 January to the end of the 7th, in
// Vancouver, by itself, and again the year after.
func TestHomeNewYear(t *testing.T) {
	t.Parallel()
	fc := clockAt(newYear.Add(-aSecond))
	e := newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.Site = web.Handler() })
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{newYear.Add(-aSecond), ""},
		{newYear, "Happy New Year 2027"},
		{newYear.AddDate(0, 0, 7).Add(-aSecond), "Happy New Year 2027"},
		{newYear.AddDate(0, 0, 7), ""},
		{newYear.AddDate(1, 0, 0), "Happy New Year 2028"},
	} {
		fc.Advance(c.at.Sub(fc.Now()))
		page := string(e.do("GET", "/", nil).want(t, http.StatusOK).body)
		if got := strings.Contains(page, "Happy New Year"); got != (c.want != "") || !strings.Contains(page, c.want) {
			t.Errorf("at %v the page greets %v, want %q", c.at, got, c.want)
		}
	}
}
