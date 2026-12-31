package gateway

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/past5/communitytokens.org/internal/store"
)

// leaveNetwork takes a box off the network for its producer (POST /api/boxes/{name}/leave, ADR
// 0069), as admin release-name does for the operator. It needs both of the box's secrets: the owner
// key in Authorization, and in the body the box token that the box's own computer holds. An unknown
// box and every wrong secret get the same 403. A second request from a producer whose box has left
// gets 200 with already_left, since the first answer may have been lost.
func (g *Gateway) leaveNetwork(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var req struct {
		BoxToken string `json:"box_token"`
	}
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	name := r.PathValue("name")
	key, _ := bearer(r)
	b, err := g.st.GetBox(sctx, name)
	if err != nil && !errors.Is(err, store.ErrNoRows) {
		internalError(w, "leave", err)
		return
	}
	if err == nil {
		proved, perr := g.ownerKeyProves(sctx, b, key)
		if perr != nil {
			internalError(w, "leave", perr)
			return
		}
		if !proved || !secretOK(req.BoxToken, b.TokenHash) {
			g.refuseLeave(w, r, wrongLeaveSecrets)
			return
		}
		if b.Disabled { // leaving would free the name and show the ledger rows the operator hid
			g.refuseLeave(w, r, "box is disabled")
			return
		}
		err = g.st.LeaveBox(sctx, b.Name, b.OwnerKeyID, b.TokenHash)
	}
	already := false
	if errors.Is(err, store.ErrNoRows) { // no such box, or it changed since it was read
		if already, err = g.hasLeft(sctx, name, key, req.BoxToken); err == nil && !already {
			g.refuseLeave(w, r, wrongLeaveSecrets)
			return
		}
	}
	if err != nil {
		internalError(w, "leave", err)
		return
	}
	if !already {
		g.hub.drop(b.Name, "its producer took the box off the network")
		g.invalidateCardAgg(b.Name)
		g.board.mu.Lock()
		g.board.body = nil
		g.board.mu.Unlock()
		log.Printf("box %s: left the network (owner key %s)", b.Name, b.OwnerKeyID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"box": name, "left": true, "already_left": already})
}

const wrongLeaveSecrets = "the owner key and the box token must both belong to the box that leaves"

// refuseLeave answers a leave with 403 and msg, and counts it against the client's address in the
// limiter that failed uninvited enrollments use.
func (g *Gateway) refuseLeave(w http.ResponseWriter, r *http.Request, msg string) {
	if !g.enrollUninvitedIP.allow(g.clientNetwork(r), g.now(), enrollUninvitedIPPerMinute, 0) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
		return
	}
	writeError(w, http.StatusForbidden, msg)
}

// hasLeft reports whether token was the token of a box called name that is gone, and key is an
// ordinary enabled key, as an owner key is once its box has left.
func (g *Gateway) hasLeft(ctx context.Context, name, key, token string) (bool, error) {
	if key == "" || token == "" {
		return false, nil
	}
	k, err := g.st.KeyByHash(ctx, hashSecret(key))
	if errors.Is(err, store.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if k.Disabled || k.IsExpired(g.now()) || k.OwnerBox != "" {
		return false, nil
	}
	return g.st.BoxLeft(ctx, name, hashSecret(token))
}
