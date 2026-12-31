package gateway

import (
	mathrand "math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// mixedPool is six boxes with different records, loads and sizes, and the book that holds the records.
func mixedPool() (*scoreBook, []unifiedCandidate) {
	book := &scoreBook{scores: map[workKey]boxScore{}}
	var cands []unifiedCandidate
	for _, b := range []struct {
		box, model            string
		reliability, standard float64
		running, slots        int
	}{
		{"a", "one:35b", 0.95, 6, 0, 2}, {"b", "two:8b", 0.9, 3, 1, 2}, {"c", "three:1b", 1, 1, 0, 4},
		{"d", "four:30b", 0.8, 14, 0, 1}, {"e", "five:14b", 0.97, 5, 2, 2}, {"f", "six:8b", 0.2, 300, 0, 2},
	} {
		models := []proto.Model{{Name: b.model}, {Name: "flux"}}
		for _, m := range models {
			for _, kind := range []string{proto.CapChat, proto.CapImages} {
				book.scores[workKey{boxModel{b.box, m.Name}, kind}] = boxScore{kind: kind, reliability: b.reliability, standard: b.standard, served: true}
			}
		}
		cands = append(cands, unifiedCandidate{box: b.box, model: b.model, snap: boxSnapshot{name: b.box, slots: b.slots, running: b.running, models: models}})
	}
	return book, cands
}

// drawsOf is n orders of cands for one kind of call, each as its boxes' letters.
func drawsOf(n int, order func(cands []unifiedCandidate) []unifiedCandidate, cands []unifiedCandidate) string {
	var out []string
	for range n {
		var boxes strings.Builder
		for _, c := range order(slices.Clone(cands)) {
			boxes.WriteString(c.box)
		}
		out = append(out, boxes.String())
	}
	return strings.Join(out, " ")
}

// TestOrderWithNoTest (#282): the orders below were written down from the release before the pool's
// A/B test. With no test, and from the same random numbers, the pool gives them still.
func TestOrderWithNoTest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, reqCap, model, want string }{
		{"auto chat", proto.CapChat, unifiedModelAuto, "cabdfe bacdfe abdcfe bcadfe abdcfe cabdfe abdcfe acbdfe bcadfe bacdfe cabdfe dacbfe"},
		{"a named model", proto.CapChat, "named", "acbdfe cbadfe cbadfe bacdfe cbdafe acbdfe cbadfe cabdfe bacdfe bcadfe acbdfe dcabfe"},
		{"auto images", proto.CapImages, unifiedModelAuto, "bcadfe acbdfe cadbfe abcdfe cdabfe bacdfe cdabfe bcadfe abdcfe acbdfe bcadfe dbcafe"},
	} {
		seeded := mathrand.New(mathrand.NewPCG(7, 8)) //nolint:gosec // G404: a test's draw
		e := newGatewayEnv(t, newFakeClock(), quietHub, func(g *Gateway) { g.random = seeded.Float64 })
		book, cands := mixedPool()
		e.gw.performance.book.Store(book)
		got := drawsOf(12, func(cands []unifiedCandidate) []unifiedCandidate {
			healthy, _ := e.gw.orderPool(cands, tc.reqCap, tc.model, false, false)
			return healthy
		}, cands)
		if got != tc.want {
			t.Errorf("%s: the orders are\n%q, want\n%q", tc.name, got, tc.want)
		}
	}
}
