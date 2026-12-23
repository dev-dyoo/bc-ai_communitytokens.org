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
	if err := st.AddGatewayInvite(ctx, "inv_hash_1", "Fraser steward", now); err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollConstellationGateway(ctx, "inv_hash_1", gw, now); err != nil {
		t.Fatalf("EnrollConstellationGateway: %v", err)
	}
	if err := st.EnrollConstellationGateway(ctx, "inv_hash_1", gw, now); !errors.Is(err, ErrGatewayInviteUsed) {
		t.Fatalf("second use of invite = %v, want ErrGatewayInviteUsed", err)
	}

	// Second invite cannot reuse the same gateway id.
	if err := st.AddGatewayInvite(ctx, "inv_hash_2", "Duplicate", now.Add(time.Second)); err != nil {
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
