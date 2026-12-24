package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
)

// TestOldMetalGuessReadAsUnset fails when a card or a posted profile that carries the 75% guess of
// an agent before 0.1.21 is read as detected, or when a limit an agent did detect is dropped. The
// report shows the hardware it used, so a dropped guess leaves gpu_allocatable_gb out.
func TestOldMetalGuessReadAsUnset(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock())
	var ownerKey string
	for _, tc := range []struct {
		box, version string
		limitGB      int
		usableGB     int
		basis        string
	}{
		{"old-guess", "0.1.20", 24, 20, recommend.BasisEstimated},
		{"old-owner-set", "0.1.20", 28, 27, recommend.BasisDetected},
		{"no-version", "", 24, 20, recommend.BasisEstimated},
		{"new-unset", "0.1.21", 0, 20, recommend.BasisEstimated},
		{"new-owner-set", "0.1.21", 24, 23, recommend.BasisDetected},
	} {
		card := testCard(tc.box)
		card.AgentVersion = tc.version
		card.Hardware = proto.Hardware{Chip: "Apple M2 Max", MemoryGB: 32, GPU: "Apple M2 Max", GPUCores: 30, OS: "macOS 15.7",
			Arch: "arm64", MemoryArchitecture: "unified", GPUVendor: "apple", GPUCount: 1, GPUAllocatableGB: tc.limitGB}
		ownerKey = e.enroll(tc.box, card, "Studio").ownerKey

		for _, req := range []struct{ method, path, body string }{
			{http.MethodGet, "/api/boxes/" + tc.box + "/recommendations", ""},
			{http.MethodPost, "/api/recommend", `{}`},
		} {
			resp := e.recommend(t, req.method, req.path, ownerKey, req.body).want(t, http.StatusOK)
			var rep recommend.Report
			resp.decode(t, &rep)
			c := rep.Classification
			if c.UsableGPUMemoryGB != tc.usableGB || c.UsableGPUMemoryBasis != tc.basis {
				t.Errorf("%s %s: usable %d GB (%q), want %d (%s)", tc.box, req.method, c.UsableGPUMemoryGB, c.UsableGPUMemoryBasis, tc.usableGB, tc.basis)
			}
			if detected := rep.Hardware.GPUAllocatableGB != 0; detected != (tc.basis == recommend.BasisDetected) {
				t.Errorf("%s %s: report shows gpu_allocatable_gb %d for a budget that is %s", tc.box, req.method, rep.Hardware.GPUAllocatableGB, tc.basis)
			}
		}
	}

	// A posted profile names no agent version, so the exact guess counts as unset there too.
	var rep recommend.Report
	e.recommend(t, http.MethodPost, "/api/recommend", ownerKey,
		`{"hardware":{"Chip":"Apple M4","MemoryGB":16,"OS":"macOS 15.7","Arch":"arm64","gpu_allocatable_gb":12}}`).
		want(t, http.StatusOK).decode(t, &rep)
	if c := rep.Classification; c.UsableGPUMemoryGB != 9 || c.UsableGPUMemoryBasis != recommend.BasisEstimated {
		t.Errorf("posted 16 GB profile: usable %d GB (%q), want 9 (estimated)", c.UsableGPUMemoryGB, c.UsableGPUMemoryBasis)
	}
}

func (e *gwEnv) recommend(t *testing.T, method, path, bearer, body string) apiResp {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.Host = "communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+bearer)
	return e.serve(r)
}
