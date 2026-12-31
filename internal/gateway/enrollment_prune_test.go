package gateway

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/store"
)

// TestEnrollmentsAreForgotten (ADR 0110): what an enrollment said of a computer goes a day after the
// enrollment ended, at the start and then once a day, and the box it brought keeps its card.
func TestEnrollmentsAreForgotten(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	joined, left := e.enroll("sev", testCard("sev"), ""), e.begin("den", testCard("den"), "")
	e.clock.Advance(enrollmentKept)
	e.gw.StartEnrollmentPrune(t.Context())
	waitFor(t, "the first look", func() bool { return e.clock.dueIn(enrollmentPruneEvery) })
	var s statusJSON
	e.status(left.code, left.browser).want(t, http.StatusOK).decode(t, &s)
	if s.State != "expired" || s.Machine == nil || s.Machine.Hostname != "den" {
		t.Errorf("within a day the page reads %+v, want the expired enrollment with its computer", s)
	}
	e.clock.Advance(enrollmentPruneEvery)
	waitFor(t, "the next look", func() bool { return e.clock.dueIn(enrollmentPruneEvery) })
	if _, err := e.st.GetEnrollment(t.Context(), hashSecret(left.code)); !errors.Is(err, store.ErrNoRows) {
		t.Errorf("an enrollment that brought no box is still there: %v", err)
	}
	e.status(left.code, left.browser).wantError(t, http.StatusNotFound, "unknown enrollment code")
	s = statusJSON{}
	e.status(joined.code, joined.browser).want(t, http.StatusOK).decode(t, &s)
	if s.State != "confirmed" || s.Machine == nil || s.Machine.Hostname != "" || s.Machine.Hardware.Chip != "Apple M4 Max" || len(s.Machine.Models) != 0 {
		t.Errorf("a confirmed enrollment keeps %+v, want its hardware alone", s)
	}
	if b, err := e.st.GetBox(t.Context(), "sev"); err != nil || !strings.Contains(b.CardJSON, "qwen4:35b-a3b") {
		t.Errorf("the box's card: %s, %v", b.CardJSON, err)
	}
}
