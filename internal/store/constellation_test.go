package store

import (
	"errors"
	"testing"
	"time"
)

func TestConstellationStoreLifecycle(t *testing.T) {
	st, _ := openTest(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)

	// Unknown invite is refused.
	gw := ConstellationGateway{
		ID:             "fraser-valley",
		Name:           "Fraser Valley Community Gateway",
		PublicURL:      "https://fraser.example.org",
		Location:       "Fraser Valley, BC",
		PublicKey:      "pub_key_1",
		TokenHash:      "tok_hash_1",
		OptInDashboard: true,
		OpenToMembers:  true,
	}
	if err := st.EnrollConstellationGateway(ctx, "missing", gw, now); !errors.Is(err, ErrNoRows) {
		t.Fatalf("EnrollConstellationGateway(missing) = %v, want ErrNoRows", err)
	}

	// Issue invite, enroll, and confirm single-use consumption.
	if err := st.AddGatewayInvite(ctx, "inv_hash_1", "Fraser steward", "", now); err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollConstellationGateway(ctx, "inv_hash_1", gw, now); err != nil {
		t.Fatalf("EnrollConstellationGateway: %v", err)
	}
	if err := st.EnrollConstellationGateway(ctx, "inv_hash_1", gw, now); !errors.Is(err, ErrGatewayInviteUsed) {
		t.Fatalf("second use of invite = %v, want ErrGatewayInviteUsed", err)
	}

	// Second invite cannot reuse the same gateway id.
	if err := st.AddGatewayInvite(ctx, "inv_hash_2", "Duplicate", "", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollConstellationGateway(ctx, "inv_hash_2", gw, now.Add(time.Second)); !errors.Is(err, ErrGatewayTaken) {
		t.Fatalf("duplicate gateway id = %v, want ErrGatewayTaken", err)
	}

	// Lookup by id and token hash.
	got, err := st.ConstellationGatewayByTokenHash(ctx, "tok_hash_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "fraser-valley" || !got.OptInDashboard || got.Disabled {
		t.Fatalf("unexpected gateway row: %+v", got)
	}

	// Heartbeat updates metadata, opt-in state, payload, and timestamp.
	hbAt := now.Add(30 * time.Second)
	if err := st.UpdateConstellationHeartbeat(ctx, "fraser-valley", "Fraser Valley Hub", "https://fraser.example.org", "Abbotsford, BC", true, true, `{"online_boxes":3}`, "sig1", hbAt); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetConstellationGateway(ctx, "fraser-valley")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Fraser Valley Hub" || got.Location != "Abbotsford, BC" || got.HeartbeatJSON != `{"online_boxes":3}` || got.LastHeartbeatAt == nil || !got.LastHeartbeatAt.Equal(hbAt) {
		t.Fatalf("unexpected gateway after heartbeat: %+v", got)
	}

	// Opt-out, disable, list, and delete.
	if err := st.SetConstellationOptIn(ctx, "fraser-valley", false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetConstellationDisabled(ctx, "fraser-valley", true); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListConstellationGateways(ctx)
	if err != nil || len(list) != 1 || list[0].OptInDashboard || !list[0].Disabled {
		t.Fatalf("ListConstellationGateways = %+v, err=%v", list, err)
	}
	if err := st.DeleteConstellationGateway(ctx, "fraser-valley"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetConstellationGateway(ctx, "fraser-valley"); !errors.Is(err, ErrNoRows) {
		t.Fatalf("GetConstellationGateway after delete = %v, want ErrNoRows", err)
	}
}

// TestGatewayInviteHoldsItsAddress: an invite made for one address enrolls that address alone, and
// a refused try leaves it unused. An invite made without one takes the address it is used with.
func TestGatewayInviteHoldsItsAddress(t *testing.T) {
	st, _ := openTest(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	if err := st.AddGatewayInvite(ctx, "tied", "Frankfurt", "https://frankfurt.example.org", now); err != nil {
		t.Fatal(err)
	}
	if err := st.AddGatewayInvite(ctx, "open", "Older", "", now); err != nil {
		t.Fatal(err)
	}
	invites, err := st.ListGatewayInvites(ctx)
	if err != nil || len(invites) != 2 {
		t.Fatalf("ListGatewayInvites = %+v, %v", invites, err)
	}
	for _, inv := range invites {
		if want := map[string]string{"tied": "https://frankfurt.example.org"}[inv.Code]; inv.PublicURL != want {
			t.Errorf("invite %s is for %q, want %q", inv.Code, inv.PublicURL, want)
		}
	}

	gw := ConstellationGateway{ID: "frankfurt", Name: "Frankfurt", PublicURL: "https://other.example.org", TokenHash: "h1"}
	if err := st.EnrollConstellationGateway(ctx, "tied", gw, now); !errors.Is(err, ErrGatewayAddress) {
		t.Fatalf("enrolling another address = %v, want ErrGatewayAddress", err)
	}
	if _, err := st.GetConstellationGateway(ctx, "frankfurt"); !errors.Is(err, ErrNoRows) {
		t.Fatalf("a refused enrollment left a gateway: %v", err)
	}
	gw.PublicURL = "https://frankfurt.example.org"
	if err := st.EnrollConstellationGateway(ctx, "tied", gw, now); err != nil {
		t.Fatalf("enrolling the invite's address: %v", err)
	}
	old := ConstellationGateway{ID: "older", Name: "Older", PublicURL: "https://older.example.org", TokenHash: "h2"}
	if err := st.EnrollConstellationGateway(ctx, "open", old, now); err != nil {
		t.Fatalf("an invite without an address: %v", err)
	}
}

// TestHeartbeatNeverMovesAGateway: a heartbeat is stored only while the gateway stands at the
// address it was checked against, so one read before a steward's move cannot undo the move.
func TestHeartbeatNeverMovesAGateway(t *testing.T) {
	st, _ := openTest(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	if err := st.AddGatewayInvite(ctx, "inv", "Frankfurt", "", now); err != nil {
		t.Fatal(err)
	}
	gw := ConstellationGateway{ID: "frankfurt", Name: "Frankfurt", PublicURL: "https://old.example.org", TokenHash: "h1"}
	if err := st.EnrollConstellationGateway(ctx, "inv", gw, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetConstellationURL(ctx, "frankfurt", "https://new.example.org"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetConstellationURL(ctx, "missing", "https://new.example.org"); !errors.Is(err, ErrNoRows) {
		t.Fatalf("moving an unknown gateway = %v, want ErrNoRows", err)
	}
	if err := st.UpdateConstellationHeartbeat(ctx, "frankfurt", "Renamed", "https://old.example.org", "", true, true, "{}", "s", now); !errors.Is(err, ErrGatewayAddress) {
		t.Fatalf("a heartbeat from the old address = %v, want ErrGatewayAddress", err)
	}
	got, err := st.GetConstellationGateway(ctx, "frankfurt")
	if err != nil {
		t.Fatal(err)
	}
	if got.PublicURL != "https://new.example.org" || got.Name != "Frankfurt" || got.LastHeartbeatAt != nil {
		t.Fatalf("the refused heartbeat changed the gateway: %+v", got)
	}
	if err := st.UpdateConstellationHeartbeat(ctx, "missing", "x", "https://new.example.org", "", true, true, "{}", "s", now); !errors.Is(err, ErrNoRows) {
		t.Fatalf("a heartbeat for an unknown gateway = %v, want ErrNoRows", err)
	}
	if err := st.UpdateConstellationHeartbeat(ctx, "frankfurt", "Renamed", "https://new.example.org", "", true, true, "{}", "s", now); err != nil {
		t.Fatal(err)
	}
}
