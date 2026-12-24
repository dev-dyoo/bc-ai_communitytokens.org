package store

import (
	"testing"
	"time"
)

// TestReferralEnrollmentAndPreservation verifies referred_by persists on new boxes for active
// referrers, drops self-referrals, unknown or disabled referrers, and stays intact across
// re-enrollments.
func TestReferralEnrollmentAndPreservation(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

	must(t, s.InsertBox(ctx, Box{Name: "kk-box", OwnerKeyID: "owner-kk", CreatedAt: t0}))
	must(t, s.InsertBox(ctx, Box{Name: "disabled-box", OwnerKeyID: "owner-dis", CreatedAt: t0, Disabled: true}))

	confirm := func(code, box, referredBy, proof string, now time.Time) {
		t.Helper()
		inv := "inv-" + code
		must(t, s.InsertInvite(ctx, inv, ""))
		must(t, s.InsertEnrollment(ctx, Enrollment{
			Code:       code,
			Box:        box,
			State:      "waiting",
			ExpiresAt:  now.Add(10 * time.Minute),
			Invite:     inv,
			Proof:      proof,
			ReferredBy: referredBy,
		}))
		must(t, s.RedeemEnrollment(ctx, code, "rs-"+code, "ch-"+code, `{"hostname":"h"}`, proof, now))
		_, _, err := s.ConfirmEnrollment(ctx, Confirm{
			Code:       code,
			MachineID:  "m-" + code,
			OwnerKey:   Key{ID: "owner-" + code, Hash: "h-" + code, CreatedAt: now},
			TokenUntil: now.Add(10 * time.Minute),
			Now:        now,
		})
		must(t, err)
	}

	// Valid referrer persists on initial enrollment.
	confirm("c-pal", "pal-box", "kk-box", "", t0.Add(time.Minute))
	pal, err := s.GetBox(ctx, "pal-box")
	must(t, err)
	if pal.ReferredBy != "kk-box" {
		t.Fatalf("pal-box referred_by = %q, want kk-box", pal.ReferredBy)
	}

	// Re-enrolling pal-box with an empty or different referrer preserves kk-box.
	confirm("c-pal-re1", "pal-box", "", pal.OwnerKeyID, t0.Add(2*time.Minute))
	pal, err = s.GetBox(ctx, "pal-box")
	must(t, err)
	if pal.ReferredBy != "kk-box" {
		t.Fatalf("pal-box referred_by after empty re-enroll = %q, want kk-box", pal.ReferredBy)
	}

	must(t, s.InsertBox(ctx, Box{Name: "other-box", OwnerKeyID: "owner-other", CreatedAt: t0}))
	confirm("c-pal-re2", "pal-box", "other-box", pal.OwnerKeyID, t0.Add(3*time.Minute))
	pal, err = s.GetBox(ctx, "pal-box")
	must(t, err)
	if pal.ReferredBy != "kk-box" {
		t.Fatalf("pal-box referred_by after changed re-enroll = %q, want kk-box", pal.ReferredBy)
	}

	// Self-referral, unknown referrer, and disabled referrer are ignored cleanly.
	for _, tc := range []struct {
		code, box, ref string
	}{
		{"c-self", "self-box", "self-box"},
		{"c-unknown", "unk-box", "nobody-box"},
		{"c-disabled", "dis-ref-box", "disabled-box"},
	} {
		confirm(tc.code, tc.box, tc.ref, "", t0.Add(4*time.Minute))
		got, err := s.GetBox(ctx, tc.box)
		must(t, err)
		if got.ReferredBy != "" {
			t.Errorf("%s (ref %q) persisted referred_by = %q, want empty", tc.box, tc.ref, got.ReferredBy)
		}
	}
}
