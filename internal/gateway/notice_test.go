package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/proto"
)

func TestUnsupportedLegacyAgentGetsClearCloseReason(t *testing.T) {
	e := newEnv(t, nil, func(h *Hub) {
		h.MinAgentVersion = "0.1.14"
		h.LatestAgentVersion = "0.1.16"
		h.UpdateReason = "protocol requires capability headers"
	})
	e.addBox("legacy-box", "tok-legacy")

	ws, _, err := e.dialAgent("tok-legacy")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	c := proto.NewCodec(ws)
	if err := c.Send(t.Context(), proto.Frame{
		T:    "hello",
		Card: &proto.Card{Hostname: "old-mac", AgentVersion: "0.1.12", Models: []proto.Model{{Name: "m1"}}},
	}); err != nil {
		t.Fatalf("send hello: %v", err)
	}

	_, err = c.Recv(t.Context())
	if err == nil {
		t.Fatal("expected unsupported legacy agent to be closed, got welcome")
	}
	var ce websocket.CloseError
	if !errors.As(err, &ce) {
		t.Fatalf("expected websocket.CloseError, got %T: %v", err, err)
	}
	if ce.Code != websocket.StatusPolicyViolation {
		t.Fatalf("close code = %v, want StatusPolicyViolation", ce.Code)
	}
	if len(ce.Reason) > 123 {
		t.Fatalf("close reason exceeds RFC 6455 123-byte cap (%d bytes): %q", len(ce.Reason), ce.Reason)
	}
	for _, want := range []string{"0.1.12", "0.1.14", "update"} {
		if !strings.Contains(strings.ToLower(ce.Reason), want) {
			t.Errorf("close reason %q missing %q", ce.Reason, want)
		}
	}
	if e.hub.Online("legacy-box") {
		t.Fatal("unsupported box should not be marked online")
	}
}

func TestUnsupportedModernAgentReceivesStructuredNotice(t *testing.T) {
	e := newEnv(t, nil, func(h *Hub) {
		h.MinAgentVersion = "0.2.0"
		h.LatestAgentVersion = "0.2.1"
		h.UpdateReason = "relay frame v2 required"
	})
	e.addBox("modern-box", "tok-modern")

	ws, _, err := e.dialAgent("tok-modern")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	c := proto.NewCodec(ws)
	if err := c.Send(t.Context(), proto.Frame{
		T:    "hello",
		Card: &proto.Card{Hostname: "new-mac", AgentVersion: "0.1.16", Models: []proto.Model{{Name: "m1"}}},
	}); err != nil {
		t.Fatalf("send hello: %v", err)
	}

	f, err := c.Recv(t.Context())
	if err != nil {
		t.Fatalf("expected notice frame before close, got err: %v", err)
	}
	if f.T != "notice" || f.Notice == nil {
		t.Fatalf("got frame %+v, want notice frame", f)
	}
	if f.Notice.Level != "required" || f.Notice.Code != "unsupported_version" {
		t.Errorf("notice = %+v", f.Notice)
	}
	if f.Notice.CurrentVersion != "0.1.16" || f.Notice.MinVersion != "0.2.0" || f.Notice.LatestVersion != "0.2.1" {
		t.Errorf("versions = %+v", f.Notice)
	}
	if !strings.Contains(f.Notice.Message, "relay frame v2 required") {
		t.Errorf("message %q missing custom reason", f.Notice.Message)
	}
	if !strings.Contains(f.Notice.UpdateCommand, "ct-agent update") {
		t.Errorf("update command = %q", f.Notice.UpdateCommand)
	}

	// Gateway closes cleanly right after delivering the notice.
	if _, err := c.Recv(t.Context()); err == nil {
		t.Fatal("expected connection close after required notice")
	}
	if e.hub.Online("modern-box") {
		t.Fatal("unsupported box should not be online")
	}
}

func TestSupportedOutdatedAgentGetsAdvisoryWelcomeNotice(t *testing.T) {
	e := newEnv(t, nil, func(h *Hub) {
		h.LatestAgentVersion = "0.1.18"
	})
	e.addBox("outdated-box", "tok-outdated")

	ws, _, err := e.dialAgent("tok-outdated")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	c := proto.NewCodec(ws)
	if err := c.Send(t.Context(), proto.Frame{
		T:    "hello",
		Card: &proto.Card{Hostname: "mac", AgentVersion: "0.1.16", Models: []proto.Model{{Name: "m1"}}},
	}); err != nil {
		t.Fatalf("send hello: %v", err)
	}

	f, err := c.Recv(t.Context())
	if err != nil {
		t.Fatalf("recv welcome: %v", err)
	}
	if f.T != "welcome" || f.Notice == nil {
		t.Fatalf("frame = %+v, want welcome with advisory notice", f)
	}
	if f.Notice.Level != "advisory" || f.Notice.Code != "update_available" || f.Notice.LatestVersion != "0.1.18" {
		t.Errorf("notice = %+v", f.Notice)
	}
	if !strings.Contains(f.Notice.UpdateCommand, "ct-agent update") {
		t.Errorf("update command = %q", f.Notice.UpdateCommand)
	}
	waitOnline(t, e.hub, "outdated-box")
}

func waitOnline(t *testing.T, h *Hub, box string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !h.Online(box) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s to come online", box)
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-t.Context().Done():
			timer.Stop()
			t.Fatalf("context ended waiting for %s to come online", box)
		case <-timer.C:
		}
	}
}

func TestNotifyBoxLivePushAndRequiredDisconnect(t *testing.T) {
	e := newEnv(t, nil)
	e.addBox("live-modern", "tok-live-modern")
	e.addBox("live-legacy", "tok-live-legacy")

	wsMod, _, err := e.dialAgent("tok-live-modern")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wsMod.CloseNow() }()
	cMod := proto.NewCodec(wsMod)
	if err := cMod.Send(t.Context(), proto.Frame{T: "hello", Card: &proto.Card{Hostname: "m", AgentVersion: "0.1.16", Models: []proto.Model{{Name: "m1"}}}}); err != nil {
		t.Fatal(err)
	}
	if w, err := cMod.Recv(t.Context()); err != nil || w.T != "welcome" {
		t.Fatalf("modern welcome: %+v %v", w, err)
	}
	waitOnline(t, e.hub, "live-modern")

	wsLeg, _, err := e.dialAgent("tok-live-legacy")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wsLeg.CloseNow() }()
	cLeg := proto.NewCodec(wsLeg)
	if err := cLeg.Send(t.Context(), proto.Frame{T: "hello", Card: &proto.Card{Hostname: "l", AgentVersion: "0.1.12", Models: []proto.Model{{Name: "m1"}}}}); err != nil {
		t.Fatal(err)
	}
	if w, err := cLeg.Recv(t.Context()); err != nil || w.T != "welcome" {
		t.Fatalf("legacy welcome: %+v %v", w, err)
	}
	waitOnline(t, e.hub, "live-legacy")

	// Advisory broadcast reaches the modern agent without disconnecting it.
	sent := e.hub.NotifyAll(t.Context(), proto.Notice{
		Level:         "advisory",
		Code:          "update_available",
		LatestVersion: "0.1.17",
		Message:       "ct-agent 0.1.17 is available",
		UpdateCommand: "ct-agent update",
	})
	if sent != 1 {
		t.Fatalf("advisory NotifyAll delivered to %d boxes, want 1 (modern only)", sent)
	}
	f, err := cMod.Recv(t.Context())
	if err != nil || f.T != "notice" || f.Notice == nil || f.Notice.LatestVersion != "0.1.17" {
		t.Fatalf("modern live notice = %+v err=%v", f, err)
	}

	// Required notice notifies modern agent and disconnects both modern and legacy with clear reasons.
	sent = e.hub.NotifyAll(t.Context(), proto.Notice{
		Level:         "required",
		Code:          "unsupported_version",
		MinVersion:    "0.2.0",
		Message:       "ct-agent below 0.2.0 is unsupported; run ct-agent update",
		UpdateCommand: "ct-agent update",
	})
	if sent != 2 {
		t.Fatalf("required NotifyAll reached %d boxes, want 2", sent)
	}
	f, err = cMod.Recv(t.Context())
	if err != nil || f.T != "notice" || f.Notice == nil || f.Notice.Level != "required" {
		t.Fatalf("modern required notice = %+v err=%v", f, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = cLeg.Recv(ctx)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || !strings.Contains(ce.Reason, "0.2.0") {
		t.Fatalf("legacy close err = %v, want CloseError naming 0.2.0", err)
	}
}

func TestDownloadSetsAgentVersionHeader(t *testing.T) {
	e := newEnv(t, nil, func(h *Hub) {
		h.LatestAgentVersion = "0.1.16"
		h.LatestAgentRevision = "abc1234"
	})
	if got := e.hub.agentReleaseLabel(); got != "ct-agent 0.1.16 (abc1234)" {
		t.Fatalf("agentReleaseLabel = %q, want ct-agent 0.1.16 (abc1234)", got)
	}
}
