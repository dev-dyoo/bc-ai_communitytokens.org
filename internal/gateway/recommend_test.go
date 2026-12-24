package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
	"github.com/past5/communitytokens.org/internal/store"
)

// TestProviderOnlyRecommendations verifies hardware profiling and model recommendations are gated
// exclusively to active compute providers (box owner keys): unauthenticated calls get 401, consumer
// keys (even peer-vouched ones) and disabled box owners get 403, and active providers receive
// classified hardware, backend and multimodal/specific-modality picks with live fleet gaps.
func TestProviderOnlyRecommendations(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("mac-studio")
	card.Hardware = proto.Hardware{
		Chip: "Apple M2 Max", MemoryGB: 32, GPU: "Apple M2 Max", GPUCores: 30,
		OS: "macOS 15.7", Arch: "arm64", MemoryArchitecture: "unified", GPUVendor: "apple", GPUCount: 1, GPUAllocatableGB: 24,
	}
	sev := e.enroll("sev", card, "Sev Studio")

	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_consumer", Hash: hashSecret("ctk_consumer"), Label: "cons01", CreatedAt: fc.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddVouch(t.Context(), store.VouchSubjectKey, "key_consumer", "sev", fc.Now()); err != nil {
		t.Fatal(err)
	}

	call := func(method, path, bearer, body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Host = "communitytokens.org"
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		return e.serve(r)
	}

	// Unauthenticated requests are refused with 401.
	call(http.MethodGet, "/api/boxes/sev/recommendations", "", "").wantError(t, http.StatusUnauthorized, "invalid key")
	call(http.MethodPost, "/api/recommend", "", `{}`).wantError(t, http.StatusUnauthorized, "invalid key")

	// Even a peer-vouched consumer key is refused with 403 (compute providers only).
	call(http.MethodGet, "/api/boxes/sev/recommendations", "ctk_consumer", "").want(t, http.StatusForbidden)
	call(http.MethodPost, "/api/recommend", "ctk_consumer", `{}`).want(t, http.StatusForbidden)

	// Active compute provider gets full classification, backends and multimodal picks.
	var rep recommend.Report
	call(http.MethodGet, "/api/boxes/sev/recommendations", sev.ownerKey, "").want(t, http.StatusOK).decode(t, &rep)
	if rep.Classification.GPUVendor != "apple" || rep.Classification.MemoryArchitecture != "unified" || rep.BestMultimodal == nil || len(rep.Backends) == 0 {
		t.Fatalf("unexpected box recommendations: %+v", rep)
	}

	// POST /api/recommend accepts a custom target rig (e.g. planning a new Linux NVIDIA box).
	var rigRep recommend.Report
	call(http.MethodPost, "/api/recommend", sev.ownerKey,
		`{"hardware":{"Chip":"AMD Ryzen 9","MemoryGB":64,"GPU":"NVIDIA GeForce RTX 4090 (24 GB)","OS":"Ubuntu 24.04","Arch":"amd64"}}`).
		want(t, http.StatusOK).decode(t, &rigRep)
	if rigRep.Classification.GPUVendor != "nvidia" || rigRep.Classification.DiscreteVRAMGB != 24 || rigRep.Classification.OSFamily != "linux" {
		t.Fatalf("unexpected custom rig classification: %+v", rigRep.Classification)
	}

	// Invalid modality returns 400.
	call(http.MethodGet, "/api/boxes/sev/recommendations?modality=bogus", sev.ownerKey, "").want(t, http.StatusBadRequest)

	// Disabling the box revokes provider access immediately.
	if err := e.st.DisableBox(t.Context(), "sev"); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, "/api/boxes/sev/recommendations", sev.ownerKey, "").want(t, http.StatusForbidden)
}

// TestRecommendationRefusals (#408): a box's recommendations, which carry its hardware profile, open
// to its own owner key alone.
func TestRecommendationRefusals(t *testing.T) {
	e := newPerfEnv(t)
	e.add([]string{"chat"}, nil, "sev", "apr", "quiet")
	refusesAllButTheOwner(t, e, "/recommendations")
}
