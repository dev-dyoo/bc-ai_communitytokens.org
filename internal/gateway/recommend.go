package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
	"github.com/past5/communitytokens.org/internal/store"
)

// fleetSupply counts online non-test boxes per advertised capability so provider recommendations
// can highlight underserved modalities while staying strictly content-blind (ADR 0029).
func (g *Gateway) fleetSupply(ctx context.Context) map[string]int {
	supply := map[string]int{
		proto.CapChat:           0,
		proto.CapImages:         0,
		proto.CapSpeech:         0,
		proto.CapTranscriptions: 0,
		proto.CapVideos:         0,
	}
	boxes, err := g.st.ListBoxes(ctx)
	if err != nil {
		return supply
	}
	for _, b := range boxes {
		if b.Disabled || isTest(b.Name) || !g.hub.Online(b.Name) {
			continue
		}
		var c proto.Card
		_ = json.Unmarshal([]byte(b.CardJSON), &c)
		caps := proto.NormalizeCapabilities(c.Capabilities)
		if len(caps) == 0 && len(c.Models) > 0 {
			caps = []string{proto.CapChat}
		}
		for _, capName := range caps {
			supply[capName]++
		}
	}
	return supply
}

// detectedLimitSince is the first agent version that sends an Apple gpu_allocatable_gb only when the
// Mac's owner set the limit. Older agents sent 75% of memory for the rest (ADR 0043).
var detectedLimitSince = [3]int{0, 1, 21}

// profiledHardware is the hardware of card c as the recommender reads it: a limit that an older
// agent, or one whose version it cannot read, may have guessed counts as unset.
func profiledHardware(c proto.Card) proto.Hardware {
	if versionAtLeast(c.AgentVersion, detectedLimitSince) {
		return c.Hardware
	}
	return recommend.DropOldMetalGuess(c.Hardware)
}

// boxRecommendations serves GET /api/boxes/{name}/recommendations for active compute providers only
// (requires a valid box owner key via authOwnerBox).
func (g *Gateway) boxRecommendations(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	if _, ok := g.authOwnerBox(sctx, w, r); !ok {
		return
	}
	b, err := g.st.GetBox(sctx, r.PathValue("name"))
	if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
		writeError(w, http.StatusNotFound, "unknown box")
		return
	}
	if err != nil {
		internalError(w, "box recommendations", err)
		return
	}
	var c proto.Card
	_ = json.Unmarshal([]byte(b.CardJSON), &c)

	rep, err := recommend.Recommend(profiledHardware(c), recommend.Options{
		Modality:    r.URL.Query().Get("modality"),
		FleetSupply: g.fleetSupply(sctx),
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// postRecommend serves POST /api/recommend for active compute providers only (requires a valid box
// owner key via authOwnerBox). It classifies the supplied hardware profile (or the caller's own
// box hardware when omitted) against the dated Artificial Analysis open-weights catalog and live
// fleet supply.
func (g *Gateway) postRecommend(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	ownerKey, ok := g.authOwnerBox(sctx, w, r)
	if !ok {
		return
	}
	var req struct {
		Hardware *proto.Hardware `json:"hardware,omitempty"`
		Modality string          `json:"modality,omitempty"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSON(w, r, maxJSONBody, &req) {
			return
		}
	}
	var hw proto.Hardware
	if req.Hardware != nil {
		hw = recommend.DropOldMetalGuess(*req.Hardware) // the request names no agent version
	} else {
		b, err := g.st.GetBox(sctx, ownerKey.OwnerBox)
		if err != nil {
			internalError(w, "recommend box lookup", err)
			return
		}
		var c proto.Card
		_ = json.Unmarshal([]byte(b.CardJSON), &c)
		hw = profiledHardware(c)
	}
	mod := strings.TrimSpace(req.Modality)
	if mod == "" {
		mod = r.URL.Query().Get("modality")
	}
	rep, err := recommend.Recommend(hw, recommend.Options{
		Modality:    mod,
		FleetSupply: g.fleetSupply(sctx),
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
