package gateway

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/proto"
)

// noticeFrameSince is the first ct-agent version that handles a "notice" frame before "welcome"
// and live "notice" frames while connected (ADR 0044). Older agents receive a concise WebSocket
// close reason (capped at RFC 6455's 123-byte limit) when refused so they still print why.
var noticeFrameSince = [3]int{0, 1, 16}

// selfUpdateSince is the first ct-agent version with built-in "ct-agent update" (ADR 0042).
var selfUpdateSince = [3]int{0, 1, 14}

// maxCloseReasonBytes is RFC 6455's 125-byte control-frame payload cap minus the 2-byte status code.
const maxCloseReasonBytes = 123

// parseSemver parses MAJOR.MINOR.PATCH of ASCII digits.
func parseSemver(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return out, false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func compareSemver(a, b [3]int) int {
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// agentReleaseLabel formats the published ct-agent version string for the X-CT-Agent-Version
// header on /dl/ downloads (e.g. "ct-agent 0.1.16 (abc1234)" or "ct-agent 0.1.16").
func (h *Hub) agentReleaseLabel() string {
	ver := strings.TrimSpace(h.LatestAgentVersion)
	if ver == "" {
		return ""
	}
	if rev := strings.TrimSpace(h.LatestAgentRevision); rev != "" {
		return fmt.Sprintf("ct-agent %s (%s)", ver, rev)
	}
	return "ct-agent " + ver
}

// updateCommandForVersion returns the simplest update command that works on agentVersion.
func (h *Hub) updateCommandForVersion(agentVersion string) string {
	if versionAtLeast(agentVersion, selfUpdateSince) {
		return "ct-agent update"
	}
	origin := strings.TrimRight(strings.TrimSpace(h.UpdateURL), "/")
	if origin == "" {
		origin = installDefaultServer
	}
	return installCommand(origin, "--update")
}

// installDefaultServer is the gateway install.sh uses when CT_SERVER names no other.
const installDefaultServer = "https://communitytokens.org"

// installCommand is the command that fetches install.sh from the gateway at origin and runs it with
// arg, an enrollment code or --update. A gateway other than install.sh's own default names itself in
// CT_SERVER, so its code is redeemed where it was issued.
func installCommand(origin, arg string) string {
	server := ""
	if origin != installDefaultServer {
		server = "CT_SERVER=" + origin + " "
	}
	return fmt.Sprintf("curl -fsSL %s/install.sh | %ssh -s -- %s", origin, server, arg)
}

// evaluateAgentVersion checks a connecting agent's version against Hub.MinAgentVersion and
// Hub.LatestAgentVersion. When unsupported is true, the caller refuses the connection and sends
// notice (for 0.1.16+) or closes immediately with closeReason (for older agents). When unsupported
// is false, notice may still be non-nil as an advisory update message carried on welcome.
func (h *Hub) evaluateAgentVersion(agentVersion string) (notice *proto.Notice, closeReason string, unsupported bool) {
	ver := strings.TrimSpace(agentVersion)
	cmd := h.updateCommandForVersion(ver)
	docsURL := strings.TrimSpace(h.UpdateURL)

	if minStr := strings.TrimSpace(h.MinAgentVersion); minStr != "" {
		if minVer, ok := parseSemver(minStr); ok {
			gotVer, parsed := parseSemver(ver)
			if !parsed || compareSemver(gotVer, minVer) < 0 {
				shown := ver
				if shown == "" {
					shown = "unknown"
				}
				msg := fmt.Sprintf("ct-agent %s is no longer supported by this gateway (minimum %s)", shown, minStr)
				if reason := strings.TrimSpace(h.UpdateReason); reason != "" {
					msg += ": " + reason
				}
				msg += ". Update with: " + cmd
				n := &proto.Notice{
					Level:          "required",
					Code:           "unsupported_version",
					CurrentVersion: shown,
					MinVersion:     minStr,
					LatestVersion:  strings.TrimSpace(h.LatestAgentVersion),
					Message:        msg,
					UpdateCommand:  cmd,
					DocsURL:        docsURL,
				}
				return n, formatCloseReason(shown, minStr, h.UpdateReason, versionAtLeast(ver, selfUpdateSince)), true
			}
		}
	}

	if latestStr := strings.TrimSpace(h.LatestAgentVersion); latestStr != "" {
		if latestVer, ok := parseSemver(latestStr); ok {
			if gotVer, parsed := parseSemver(ver); parsed && compareSemver(gotVer, latestVer) < 0 {
				msg := fmt.Sprintf("ct-agent %s is available (this box runs %s)", latestStr, ver)
				if reason := strings.TrimSpace(h.UpdateReason); reason != "" {
					msg += ": " + reason
				}
				return &proto.Notice{
					Level:          "advisory",
					Code:           "update_available",
					CurrentVersion: ver,
					LatestVersion:  latestStr,
					Message:        msg,
					UpdateCommand:  cmd,
					DocsURL:        docsURL,
				}, "", false
			}
		}
	}

	return nil, "", false
}

// formatCloseReason builds an RFC 6455 close reason (<= 123 UTF-8 bytes) so even legacy agents
// (< 0.1.16) that do not understand "notice" frames print why they cannot connect and how to update.
func formatCloseReason(current, minVer, why string, hasSelfUpdate bool) string {
	how := "run install.sh --update"
	if hasSelfUpdate {
		how = "run ct-agent update"
	}
	base := fmt.Sprintf("ct-agent %s unsupported (min %s); %s", current, minVer, how)
	if w := strings.TrimSpace(why); w != "" {
		withWhy := fmt.Sprintf("ct-agent %s unsupported (min %s): %s; %s", current, minVer, w, how)
		if len(withWhy) <= maxCloseReasonBytes {
			return withWhy
		}
		// Keep the core version + update instruction intact and trim the custom reason if needed.
		avail := maxCloseReasonBytes - len(base) - 2 // ": "
		if avail >= 12 {
			trimmed := truncateUTF8(w, avail-3) + "..."
			return fmt.Sprintf("ct-agent %s unsupported (min %s): %s; %s", current, minVer, trimmed, how)
		}
	}
	return truncateUTF8(base, maxCloseReasonBytes)
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	b := []byte(s[:maxBytes])
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

// NotifyBox sends a live notice to one connected box. Modern agents (0.1.16+) receive a structured
// "notice" frame. When notice.Level is "required", the gateway also closes the connection with a
// concise close reason so legacy agents (< 0.1.16) display why they were disconnected. Reports
// whether the box was reached.
func (h *Hub) NotifyBox(ctx context.Context, box string, notice proto.Notice) bool {
	h.mu.Lock()
	var ac *agentConn
	var agentVer string
	if b := h.boxes[box]; b != nil && b.conn != nil {
		ac = b.conn
		if b.card != nil {
			agentVer = b.card.AgentVersion
		}
	}
	h.mu.Unlock()
	if ac == nil {
		return false
	}
	return h.deliverLiveNotice(ctx, ac, agentVer, notice)
}

// NotifyAll sends a live notice to every currently connected box and returns how many boxes were
// reached (advisory notices skip legacy agents that ignore them; required notices reach every box).
func (h *Hub) NotifyAll(ctx context.Context, notice proto.Notice) int {
	type target struct {
		ac  *agentConn
		ver string
	}
	h.mu.Lock()
	targets := make([]target, 0, len(h.boxes))
	for _, b := range h.boxes {
		if b != nil && b.conn != nil {
			ver := ""
			if b.card != nil {
				ver = b.card.AgentVersion
			}
			targets = append(targets, target{ac: b.conn, ver: ver})
		}
	}
	h.mu.Unlock()
	reached := 0
	for _, t := range targets {
		if h.deliverLiveNotice(ctx, t.ac, t.ver, notice) {
			reached++
		}
	}
	return reached
}

func (h *Hub) deliverLiveNotice(ctx context.Context, ac *agentConn, agentVer string, notice proto.Notice) bool {
	modern := versionAtLeast(agentVer, noticeFrameSince)
	required := strings.EqualFold(strings.TrimSpace(notice.Level), "required")
	if !modern && !required {
		return false
	}
	n := notice
	if n.CurrentVersion == "" && agentVer != "" {
		n.CurrentVersion = agentVer
	}
	if n.UpdateCommand == "" {
		n.UpdateCommand = h.updateCommandForVersion(agentVer)
	}
	if modern {
		if err := h.send(ctx, ac, proto.Frame{T: "notice", Notice: &n}); err != nil {
			return false
		}
	}
	if required {
		reason := truncateUTF8(strings.TrimSpace(n.Message), maxCloseReasonBytes)
		if reason == "" {
			reason = formatCloseReason(n.CurrentVersion, n.MinVersion, "", versionAtLeast(agentVer, selfUpdateSince))
		}
		if h.conns.enter() {
			go func() {
				defer h.conns.wg.Done()
				_ = ac.ws.Close(websocket.StatusPolicyViolation, reason)
			}()
		} else {
			_ = ac.ws.Close(websocket.StatusPolicyViolation, reason)
		}
	}
	return true
}
