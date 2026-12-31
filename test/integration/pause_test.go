package integration

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
)

// TestPauseKeepsConnectionTakesNoWork (#260): ct-agent pause beside a running agent has the public card
// say paused, with no time of return, and a chat gets 503 with no Retry-After and never reaches the
// engine. ct-agent resume brings the box back on the same connection.
func TestPauseKeepsConnectionTakesNoWork(t *testing.T) {
	s := shareBox(t)
	if err := agent.Pause(s.env); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the box paused", 10*time.Second, func() bool { return s.hoursCard(t, s.name).Status == "paused" })
	if c := s.hoursCard(t, s.name); c.NextChange != nil || c.Schedule != nil {
		t.Errorf("card %+v, want no time of return and no hours", c)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(s.boxRequest(ctx, s.name, http.MethodPost, "/v1/chat/completions", s.key, s.body))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if wait, has := resp.Header["Retry-After"]; resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(b), "box paused") || has {
		t.Errorf("a chat while paused: %d, Retry-After %q, %s; want 503 box paused with no time", resp.StatusCode, wait, b)
	}
	if n := len(s.eng.Requests()); n != 0 {
		t.Errorf("the engine had %d calls from a paused box", n)
	}

	if err := agent.Resume(s.env); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the box online again", 10*time.Second, func() bool { return s.hoursCard(t, s.name).Status == "online" })
	if st, b := s.boxCall(t, s.name, http.MethodPost, "/v1/chat/completions", s.key, s.body); st != http.StatusOK || !strings.Contains(string(b), strings.TrimSpace(StubAnswer[0])) {
		t.Errorf("a chat after resume: %d %s", st, b)
	}
	if n := strings.Count(s.out.String(), "connected: "); n != 1 {
		t.Errorf("%d connections, want the one:\n%s", n, s.out)
	}
}
