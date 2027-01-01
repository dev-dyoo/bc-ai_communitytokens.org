package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// TestPeerVouchingAndVouchedOnly exercises the full zero-PII peer vouching lifecycle:
// owner-key authentication, reserved steward name, self-vouch rejection, consumer-key vouching by
// public label, ambiguous label rejection, card vouches count and vouched_only flag, Proxy 403
// gating for unvouched keys, revocation, disabled-voucher invalidation, and admin CLI commands.
func TestPeerVouchingAndVouchedOnly(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	if !reservedNames[store.VoucherSteward] {
		t.Fatal("steward must be a reserved box name")
	}

	aliceCard := testCard("alice-host")
	aliceEn := e.enroll("alice", aliceCard, "Alice Rig")

	bobCard := testCard("bob-host")
	bobCard.VouchedOnly = true
	bobEn := e.enroll("bob", bobCard, "Bob Vouched Rig")

	// Connect bob in --vouched-only mode.
	bobConn := e.connectCard("bob", bobEn.token, true, &bobCard)
	defer func() { _ = bobConn.ws.CloseNow() }()

	// Issue consumer keys, including a unique public ledger label and a colliding label pair.
	now := time.Now().UTC()
	e.addKey("key_unvouched", "ctk_unvouched", "", false)
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_friend", Label: "fr1234", Hash: hashSecret("ctk_friend_key"), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_dup_a", Label: "dup888", Hash: hashSecret("ctk_dup_a"), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_dup_b", Label: "dup888", Hash: hashSecret("ctk_dup_b"), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	e.addKey("key_disabled", "ctk_disabled_key", "", true)

	postJSON := func(path, bearerKey, body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		if bearerKey != "" {
			r.Header.Set("Authorization", "Bearer "+bearerKey)
		}
		return e.serve(r)
	}

	// 1. Regular consumer keys cannot vouch (403); missing key is 401.
	postJSON("/api/vouches", "", `{"subject_type":"box","subject_id":"bob"}`).wantError(t, 401, "invalid key")
	postJSON("/api/vouches", "ctk_unvouched", `{"subject_type":"box","subject_id":"bob"}`).wantError(t, 403, "only an enrolled box owner key can vouch")

	// 2. Self-vouching is refused for both own box and own owner key (400).
	postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"box","subject_id":"alice"}`).wantError(t, 400, "cannot vouch for your own box")
	aliceKey, err := e.st.KeyByHash(t.Context(), hashSecret(aliceEn.ownerKey))
	if err != nil {
		t.Fatal(err)
	}
	postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"key","subject_id":"`+aliceKey.ID+`"}`).wantError(t, 400, "cannot vouch for your own key")

	// 3. Ambiguous 6-char public label returns 400 without leaking key ids; revoking non-existent vouch returns 404.
	ambResp := postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"key","subject_id":"dup888"}`)
	ambResp.wantError(t, 400, "multiple keys")
	if strings.Contains(string(ambResp.body), "key_dup_a") || strings.Contains(string(ambResp.body), "key_dup_b") {
		t.Fatalf("ambiguous label error leaked key ids: %s", string(ambResp.body))
	}
	postJSON("/api/vouches/revoke", aliceEn.ownerKey, `{"subject_type":"box","subject_id":"bob"}`).wantError(t, 404, "vouch not found")

	// 4. Alice vouches for Bob's box (twice, idempotent) -> Bob's card reflects vouches=1 and vouched_only=true.
	var vr vouchResp
	postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"box","subject_id":"bob"}`).want(t, 200).decode(t, &vr)
	postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"box","subject_id":"bob"}`).want(t, 200).decode(t, &vr)
	if vr.Count != 1 || !slices.Equal(vr.Vouchers, []string{"alice"}) {
		t.Fatalf("box vouch resp: %+v", vr)
	}
	var bobView cardView
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/boxes/bob", nil)
	r.Host = "communitytokens.org"
	e.serve(r).want(t, 200).decode(t, &bobView)
	if bobView.Vouches != 1 || !bobView.VouchedOnly {
		t.Fatalf("bob card: vouches=%d vouched_only=%v", bobView.Vouches, bobView.VouchedOnly)
	}

	// 5. Unvouched consumer key is refused with 403 on Bob's --vouched-only box.
	chat := chatBody("qwen4:35b-a3b", "hello", false)
	if res := e.post("bob", "ctk_unvouched", chat); res.status != 403 || !strings.Contains(res.body, "This box takes vouched keys and box owners only.") {
		t.Fatalf("unvouched caller: got %d %s, want 403", res.status, res.body)
	}

	// 6. Active enrolled box owner (Alice) is allowed on Bob's --vouched-only box.
	ch := e.postAsync("bob", aliceEn.ownerKey, chat)
	bobConn.answer(bobConn.nextReq().ID, "welcome alice")
	if res := recv(t, ch); res.status != 200 {
		t.Fatalf("owner caller on vouched-only box: %d %s", res.status, res.body)
	}

	// 7. Alice vouches for friend's consumer key by its 6-char public ledger label -> friend is allowed on Bob's box.
	postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"key","subject_id":"fr1234"}`).want(t, 200).decode(t, &vr)
	if vr.Count != 1 || !slices.Equal(vr.Vouchers, []string{"alice"}) {
		t.Fatalf("key vouch resp: %+v", vr)
	}
	ch = e.postAsync("bob", "ctk_friend_key", chat)
	bobConn.answer(bobConn.nextReq().ID, "welcome friend")
	if res := recv(t, ch); res.status != 200 {
		t.Fatalf("vouched consumer on vouched-only box: %d %s", res.status, res.body)
	}

	// 8. Public GET /api/vouches by label does not disclose internal key_id, and disabled keys return 404.
	getR := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/vouches?subject_type=key&subject_id=fr1234", nil)
	getR.Host = "communitytokens.org"
	e.serve(getR).want(t, 200).decode(t, &vr)
	if vr.SubjectID != "fr1234" || vr.Count != 1 || !slices.Equal(vr.Vouchers, []string{"alice"}) {
		t.Fatalf("GET /api/vouches: %+v", vr)
	}
	disR := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/vouches?subject_type=key&subject_id=key_disabled", nil)
	disR.Host = "communitytokens.org"
	e.serve(disR).wantError(t, 404, "unknown key")

	// 9. Disabling voucher box Alice immediately invalidates Alice's vouches and blocks Alice's owner key.
	if err := e.st.DisableBox(t.Context(), "alice"); err != nil {
		t.Fatal(err)
	}
	if res := e.post("bob", "ctk_friend_key", chat); res.status != 403 || !strings.Contains(res.body, "This box takes vouched keys and box owners only.") {
		t.Fatalf("after disabling voucher box alice: got %d %s, want 403", res.status, res.body)
	}
	if res := e.post("bob", aliceEn.ownerKey, chat); res.status != 403 || !strings.Contains(res.body, "This box takes vouched keys and box owners only.") {
		t.Fatalf("disabled box owner on vouched-only box: got %d %s, want 403", res.status, res.body)
	}
	postJSON("/api/vouches", aliceEn.ownerKey, `{"subject_type":"box","subject_id":"bob"}`).wantError(t, 403, "box is disabled")

	// 10. Admin CLI steward vouch grants access, and revoke-vouch removes it (even revoking disabled alice's vouch works).
	var out bytes.Buffer
	if err := Admin(t.Context(), e.st, []string{"revoke-vouch", "key", "fr1234", "alice"}, &out); err != nil {
		t.Fatalf("admin revoke-vouch for disabled voucher box: %v", err)
	}
	out.Reset()
	if err := Admin(t.Context(), e.st, []string{"vouch", "key", "fr1234"}, &out); err != nil {
		t.Fatalf("admin vouch: %v", err)
	}
	if !strings.Contains(out.String(), "vouched key key_friend by steward") {
		t.Errorf("admin vouch output: %q", out.String())
	}
	ch = e.postAsync("bob", "ctk_friend_key", chat)
	bobConn.answer(bobConn.nextReq().ID, "welcome steward-vouched friend")
	if res := recv(t, ch); res.status != 200 {
		t.Fatalf("steward-vouched consumer: %d %s", res.status, res.body)
	}
	out.Reset()
	if err := Admin(t.Context(), e.st, []string{"revoke-vouch", "key", "fr1234"}, &out); err != nil {
		t.Fatalf("admin revoke-vouch: %v", err)
	}
	if res := e.post("bob", "ctk_friend_key", chat); res.status != 403 || !strings.Contains(res.body, "This box takes vouched keys and box owners only.") {
		t.Fatalf("after revoke: got %d %s, want 403", res.status, res.body)
	}
}

// TestVouchedOnlyRefusalNamesLabel: a vouched-only box refuses a caller without a vouch with a
// message that names the caller's own key label, which is public, and says how to get vouched. The
// key itself never comes back. A key without a label gets the same advice without one.
func TestVouchedOnlyRefusalNamesLabel(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	bobCard := testCard("bob-host")
	bobCard.VouchedOnly = true
	bobEn := e.enroll("bob", bobCard, "Bob Vouched Rig")
	bobConn := e.connectCard("bob", bobEn.token, true, &bobCard)
	defer func() { _ = bobConn.ws.CloseNow() }()
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_stranger", Label: "ab2cde", Hash: hashSecret("ctk_ab2cdestrangerkey"), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	e.addKey("key_nolabel", "ctk_nolabel", "", false)
	chat := chatBody("qwen4:35b-a3b", "hello", false)
	for _, tc := range []struct{ secret, want string }{
		{"ctk_ab2cdestrangerkey", "This box takes vouched keys and box owners only. Share your key's label, ab2cde, " +
			"with someone who runs a box and ask them to vouch for it."},
		{"ctk_nolabel", "This box takes vouched keys and box owners only. Share your key's label " +
			"with someone who runs a box and ask them to vouch for it."},
	} {
		res := e.post("bob", tc.secret, chat)
		var body struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(res.body), &body); err != nil {
			t.Fatalf("%s: answer %q is not JSON: %v", tc.secret, res.body, err)
		}
		if res.status != http.StatusForbidden || body.Error.Message != tc.want {
			t.Errorf("caller %s without a vouch: got %d %q, want 403 %q", tc.secret, res.status, body.Error.Message, tc.want)
		}
		if strings.Contains(res.body, tc.secret) {
			t.Errorf("the refusal echoes the key: %s", res.body)
		}
	}
}

// TestDisabledOwnerKeyVoidsVouches: ct-gateway admin disable-key on a voucher's owner key stops
// its vouches counting, so a consumer key it vouched for is refused on a vouched-only box, and
// admin enable-key on it restores them.
func TestDisabledOwnerKeyVoidsVouches(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	bobCard := testCard("bob-host")
	bobCard.VouchedOnly = true
	bobEn := e.enroll("bob", bobCard, "Bob Vouched Rig")
	bobConn := e.connectCard("bob", bobEn.token, true, &bobCard)
	defer func() { _ = bobConn.ws.CloseNow() }()
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_friend", Label: "fr1234", Hash: hashSecret("ctk_friend_key"), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	aliceKey, err := e.st.KeyByHash(t.Context(), hashSecret(aliceEn.ownerKey))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/vouches",
		strings.NewReader(`{"subject_type":"key","subject_id":"fr1234"}`))
	r.Host = "communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+aliceEn.ownerKey)
	e.serve(r).want(t, 200)

	chat := chatBody("qwen4:35b-a3b", "hello", false)
	allowed := func(when string) {
		t.Helper()
		ch := e.postAsync("bob", "ctk_friend_key", chat)
		bobConn.answer(bobConn.nextReq().ID, "welcome friend")
		if res := recv(t, ch); res.status != 200 {
			t.Fatalf("%s: got %d %s, want 200", when, res.status, res.body)
		}
	}
	allowed("vouched by alice")

	var out bytes.Buffer
	if err := Admin(t.Context(), e.st, []string{"disable-key", aliceKey.ID}, &out); err != nil {
		t.Fatalf("admin disable-key: %v", err)
	}
	ch := e.postAsync("bob", "ctk_friend_key", chat)
	select {
	case res := <-ch:
		if res.status != 403 || !strings.Contains(res.body, "This box takes vouched keys and box owners only.") {
			t.Fatalf("after disabling alice's owner key: got %d %s, want 403", res.status, res.body)
		}
	case f := <-bobConn.reqs:
		bobConn.answer(f.ID, "relayed")
		res := recv(t, ch)
		t.Fatalf("after disabling alice's owner key: the call reached the box (%d), want 403", res.status)
	case <-time.After(5 * time.Second):
		t.Fatal("after disabling alice's owner key: no response")
	}

	e.mustAdmin("enable-key", aliceKey.ID)
	allowed("alice's owner key enabled again")
}

// TestVouchAnswersKeepKeyIDs: POST /api/vouches and POST /api/vouches/revoke answer a box owner
// who named a consumer key by its ledger label with that label, since a key id goes only to the
// operator and the key holder.
func TestVouchAnswersKeepKeyIDs(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_friend", Label: "fr1234", Hash: hashSecret("ctk_friend_key"), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/vouches", "/api/vouches/revoke"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path,
			strings.NewReader(`{"subject_type":"key","subject_id":" fr1234 "}`))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+aliceEn.ownerKey)
		resp := e.serve(r).want(t, 200)
		var vr vouchResp
		resp.decode(t, &vr)
		if vr.SubjectID != "fr1234" || strings.Contains(string(resp.body), "key_friend") {
			t.Errorf("%s answered %s, want subject_id fr1234 and no key id", path, resp.body)
		}
	}
}

// TestAdminVouchByDisabledOwnerKey: ct-gateway admin vouch refuses a BY box whose owner key is
// disabled, since that box's vouches do not count, and records nothing. Once the key is enabled
// again the same command records a vouch that counts.
func TestAdminVouchByDisabledOwnerKey(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_friend", Label: "fr1234", Hash: hashSecret("ctk_friend_key"), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	aliceKey, err := e.st.KeyByHash(t.Context(), hashSecret(aliceEn.ownerKey))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Admin(t.Context(), e.st, []string{"disable-key", aliceKey.ID}, &out); err != nil {
		t.Fatalf("admin disable-key: %v", err)
	}
	out.Reset()
	err = Admin(t.Context(), e.st, []string{"vouch", "key", "fr1234", "alice"}, &out)
	if err == nil || !strings.Contains(err.Error(), "owner key") {
		t.Fatalf("admin vouch BY a box whose owner key is disabled: got %v (%q), want an error naming the owner key", err, out.String())
	}

	// A row left by the refused command would count from here on.
	e.mustAdmin("enable-key", aliceKey.ID)
	if n, err := e.st.CountActiveVouches(t.Context(), store.VouchSubjectKey, "key_friend"); err != nil || n != 0 {
		t.Fatalf("after the refused vouch: key_friend count %d %v, want 0", n, err)
	}
	if err := Admin(t.Context(), e.st, []string{"vouch", "key", "fr1234", "alice"}, &out); err != nil {
		t.Fatalf("admin vouch BY alice with her owner key enabled: %v", err)
	}
	if n, err := e.st.CountActiveVouches(t.Context(), store.VouchSubjectKey, "key_friend"); err != nil || n != 1 {
		t.Fatalf("key_friend count %d %v, want 1", n, err)
	}
}

// TestMyVouches: GET /api/vouches/mine answers a box owner with the vouches their box has given
// that stand, newest first: each subject's type, the box name or the key's 6-character label, and
// when the vouch was given. It leaves out revoked vouches, other boxes' and the steward's vouches,
// and subjects that are disabled, and never answers a key id. A missing, unknown or disabled key
// gets 401, and so does a consumer key, which has no box to vouch with.
func TestMyVouches(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	bobEn := e.enroll("bob", testCard("bob-host"), "Bob Rig")
	e.enroll("carol", testCard("carol-host"), "Carol Rig")
	daveEn := e.enroll("dave", testCard("dave-host"), "Dave Rig")
	for _, k := range []store.Key{
		{ID: "key_friend", Label: "fr2345", Hash: hashSecret("ctk_fr2345friend")},
		{ID: "key_gone", Label: "go6789", Hash: hashSecret("ctk_go6789gone")},
		{ID: "key_off", Label: "of2345", Hash: hashSecret("ctk_of2345off")},
	} {
		k.CreatedAt = fc.Now()
		if err := e.st.InsertKey(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	e.addKey("key_consumer", "ctk_consumer", "", false)
	e.addKey("key_disabled", "ctk_disabled", "", true)

	post := func(path, bearerKey, typ, id string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path,
			strings.NewReader(`{"subject_type":"`+typ+`","subject_id":"`+id+`"}`))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+bearerKey)
		return e.serve(r)
	}
	mine := func(bearerKey string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/vouches/mine", nil)
		r.Host = "communitytokens.org"
		if bearerKey != "" {
			r.Header.Set("Authorization", "Bearer "+bearerKey)
		}
		return e.serve(r)
	}
	vouch := func(by, typ, id string) {
		t.Helper()
		post("/api/vouches", by, typ, id).want(t, http.StatusOK)
		fc.Advance(time.Minute)
	}
	t0 := fc.Now()
	vouch(aliceEn.ownerKey, "box", "bob")
	vouch(aliceEn.ownerKey, "key", "fr2345")
	vouch(aliceEn.ownerKey, "key", "go6789")
	vouch(aliceEn.ownerKey, "box", "carol")
	vouch(aliceEn.ownerKey, "key", "of2345")
	vouch(bobEn.ownerKey, "key", "fr2345")
	post("/api/vouches/revoke", aliceEn.ownerKey, "key", "go6789").want(t, http.StatusOK)
	if _, err := e.admin("vouch", "key", "fr2345"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DisableBox(t.Context(), "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin("disable-key", "key_off"); err != nil {
		t.Fatal(err)
	}

	type given struct {
		SubjectType string    `json:"subject_type"`
		SubjectID   string    `json:"subject_id"`
		VouchedAt   time.Time `json:"vouched_at"`
	}
	var got struct {
		Voucher string  `json:"voucher"`
		Vouches []given `json:"vouches"`
	}
	resp := mine(aliceEn.ownerKey).want(t, http.StatusOK)
	resp.decode(t, &got)
	want := []given{{"key", "fr2345", t0.Add(time.Minute)}, {"box", "bob", t0}}
	if got.Voucher != "alice" || !slices.EqualFunc(got.Vouches, want, func(a, b given) bool {
		return a.SubjectType == b.SubjectType && a.SubjectID == b.SubjectID && a.VouchedAt.Equal(b.VouchedAt)
	}) {
		t.Errorf("alice's vouches: %s, want voucher alice and %+v", resp.body, want)
	}
	if strings.Contains(string(resp.body), "key_") {
		t.Errorf("GET /api/vouches/mine answered a key id: %s", resp.body)
	}

	// A box that has given no vouch gets an empty list.
	resp = mine(daveEn.ownerKey).want(t, http.StatusOK)
	if !strings.Contains(string(resp.body), `"vouches":[]`) {
		t.Errorf("dave's vouches: %s, want an empty list", resp.body)
	}

	mine("").wantError(t, http.StatusUnauthorized, "invalid key")
	mine("ctk_nobody").wantError(t, http.StatusUnauthorized, "invalid key")
	mine("ctk_disabled").wantError(t, http.StatusUnauthorized, "invalid key")
	mine("ctk_consumer").wantError(t, http.StatusUnauthorized, "only an enrolled box owner key can vouch")
}

// TestAdminRotateOwnerKey: ct-gateway admin rotate-owner-key issues a fresh ctk_ owner key for an
// active box, disables the previous owner key, preserves badges, box token and vouches given, and
// lets the new key vouch and view vouches right away while the old key is rejected with 401.
func TestAdminRotateOwnerKey(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	e.mustAdmin("award", "alice", "eow-founder", "founder")
	e.addKey("key_friend", "ctk_fr3456friendkey", "", false)
	if err := e.st.AddVouch(t.Context(), store.VouchSubjectKey, "key_friend", "alice", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	before, err := e.st.GetBox(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	beforeAwards, err := e.st.Awards(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Admin(t.Context(), e.st, []string{"rotate-owner-key", "alice"}, &out); err != nil {
		t.Fatalf("rotate-owner-key: %v", err)
	}
	newOwnerKey := strings.TrimSpace(out.String())
	if !keyRE.MatchString(newOwnerKey) || newOwnerKey == aliceEn.ownerKey {
		t.Fatalf("rotated owner key %q (old %q)", newOwnerKey, aliceEn.ownerKey)
	}

	// Box token, badges and prior vouches survive rotation.
	after, err := e.st.GetBox(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if after.TokenHash != before.TokenHash || after.OwnerKeyID == before.OwnerKeyID {
		t.Fatalf("box token/owner after rotate: before %+v, after %+v", before, after)
	}
	if afterAwards, err := e.st.Awards(t.Context(), "alice"); err != nil || !slices.Equal(afterAwards, beforeAwards) {
		t.Fatalf("alice awards after rotate: got %+v (%v), want %+v", afterAwards, err, beforeAwards)
	}
	if n, err := e.st.CountActiveVouches(t.Context(), store.VouchSubjectKey, "key_friend"); err != nil || n != 1 {
		t.Fatalf("alice's prior vouch count = %d %v, want 1", n, err)
	}

	// Old owner key is immediately rejected; new owner key can list and add vouches.
	req := func(method, path, bearer, body string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+bearer)
		return e.serve(r)
	}
	req(http.MethodGet, "/api/vouches/mine", aliceEn.ownerKey, "").wantError(t, http.StatusUnauthorized, "invalid key")
	req(http.MethodPost, "/api/vouches", aliceEn.ownerKey, `{"subject_type":"key","subject_id":"fr3456"}`).wantError(t, http.StatusUnauthorized, "invalid key")

	req(http.MethodGet, "/api/vouches/mine", newOwnerKey, "").want(t, http.StatusOK)
	if err := e.st.InsertKey(t.Context(), store.Key{
		ID: "key_second", Label: "se7890", Hash: hashSecret("ctk_se7890secondkey"), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	req(http.MethodPost, "/api/vouches", newOwnerKey, `{"subject_type":"key","subject_id":"se7890"}`).want(t, http.StatusOK)

	// Error cases: unknown box, disabled box, missing argument, broken output writer.
	if err := Admin(t.Context(), e.st, []string{"rotate-owner-key", "nobody"}, &out); err == nil || !strings.Contains(err.Error(), "no box") {
		t.Fatalf("unknown box: %v", err)
	}
	if err := Admin(t.Context(), e.st, []string{"rotate-owner-key"}, &out); err == nil {
		t.Fatal("missing argument succeeded")
	}
	if err := Admin(t.Context(), e.st, []string{"rotate-owner-key", "alice"}, failingWriter{}); err == nil || !strings.Contains(err.Error(), "broken pipe") {
		t.Fatalf("failing writer: %v", err)
	}
	e.mustAdmin("disable-box", "alice")
	if err := Admin(t.Context(), e.st, []string{"rotate-owner-key", "alice"}, &out); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled box: %v", err)
	}
}

// TestBoxTokenCannotRotateOwnerKey: a box token from config.json alone cannot mint a new owner
// key over HTTP (POST /api/agent/rotate-owner-key returns 404). Self-service rotation waits for
// hardware-backed Secure Enclave / TPM 2.0 proof (#117).
func TestBoxTokenCannotRotateOwnerKey(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	before, err := e.st.GetBox(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/agent/rotate-owner-key", strings.NewReader(`{"box":"alice"}`))
	r.Host = "communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+aliceEn.token)
	e.serve(r).want(t, http.StatusNotFound)

	after, err := e.st.GetBox(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if after.OwnerKeyID != before.OwnerKeyID {
		t.Fatalf("owner key changed from %q to %q", before.OwnerKeyID, after.OwnerKeyID)
	}
}

// TestKeyTrustOf: keyTrustOf reads the vouches that count from the store. The owner key of an
// enabled box is trusted as an owner; the owner of a disabled box counts only through a vouch; a
// consumer key counts through a steward or box vouch, and stops counting when the vouch is revoked
// or its voucher box is disabled.
func TestKeyTrustOf(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now().UTC()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	key := func(id, ownerBox string) store.Key {
		t.Helper()
		k := store.Key{ID: id, Label: id[len(id)-6:], Hash: hashSecret("ctk_" + id), OwnerBox: ownerBox, CreatedAt: now}
		must(st.InsertKey(ctx, k))
		return k
	}
	box := func(name, ownerKeyID string) {
		t.Helper()
		must(st.InsertBox(ctx, store.Box{Name: name, OwnerKeyID: ownerKeyID, TokenHash: hashSecret("cte_" + name), CreatedAt: now}))
	}
	want := func(name string, k store.Key, w keyTrust) {
		t.Helper()
		got, err := keyTrustOf(ctx, st, k)
		if err != nil {
			t.Fatalf("%s: keyTrustOf: %v", name, err)
		}
		if got != w {
			t.Fatalf("%s: keyTrustOf = %d, want %d", name, got, w)
		}
	}

	alice := key("key_alice1", "alice")
	box("alice", alice.ID)
	want("owner of an enabled box", alice, trustOwner)

	carol := key("key_carol1", "carol")
	box("carol", carol.ID)
	must(st.DisableBox(ctx, "carol"))
	want("owner of a disabled box", carol, trustNone)
	must(st.AddVouch(ctx, store.VouchSubjectKey, carol.ID, "alice", now))
	want("owner of a disabled box with a vouch", carol, trustVouched)

	gone := key("key_gone01", "gone")
	want("owner of a missing box", gone, trustNone)

	plain := key("key_plain1", "")
	want("consumer key with no vouch", plain, trustNone)

	stewarded := key("key_stew01", "")
	must(st.AddVouch(ctx, store.VouchSubjectKey, stewarded.ID, store.VoucherSteward, now))
	want("consumer key with a steward vouch", stewarded, trustVouched)
	must(st.RevokeVouch(ctx, store.VouchSubjectKey, stewarded.ID, store.VoucherSteward, now))
	want("consumer key whose vouch is revoked", stewarded, trustNone)

	dave := key("key_dave01", "dave")
	box("dave", dave.ID)
	friend := key("key_frnd01", "")
	must(st.AddVouch(ctx, store.VouchSubjectKey, friend.ID, "dave", now))
	want("consumer key vouched by an enabled box", friend, trustVouched)
	must(st.DisableBox(ctx, "dave"))
	want("consumer key whose only voucher box is disabled", friend, trustNone)
}

// vouchCapMsg is the refusal a box gets for its 21st key vouch.
const vouchCapMsg = "This box has given 20 key vouches. Revoke one before giving another."

// vouchDayCapMsg is the refusal a box gets for a key vouch past 20 given in 24 hours, revoked ones included.
const vouchDayCapMsg = "This box has given 20 key vouches in the last 24 hours. Try again later."

// addTestKeys inserts n consumer keys named key_cap_0 to key_cap_(n-1).
func addTestKeys(t *testing.T, e *gwEnv, n int) {
	t.Helper()
	for i := range n {
		e.exec(`INSERT INTO keys(id, hash, created_at) VALUES(?, ?, ?)`,
			fmt.Sprintf("key_cap_%d", i), fmt.Sprintf("h_cap_%d", i), time.Now().Unix())
	}
}

// TestVouchCap: a box gives at most 20 key vouches. The 21st answers 409 with the cap's text, a
// revoke frees one, vouching again for a key already vouched passes at 20, box vouches leave the
// count alone, and the steward has no cap.
func TestVouchCap(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	e.enroll("bob", testCard("bob-host"), "Bob Rig")
	addTestKeys(t, e, 22)
	post := func(path, typ, id string) apiResp {
		body := fmt.Sprintf(`{"subject_type":%q,"subject_id":%q}`, typ, id)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+aliceEn.ownerKey)
		return e.serve(r)
	}
	for i := range 20 {
		post("/api/vouches", "key", fmt.Sprintf("key_cap_%d", i)).want(t, 200)
	}
	post("/api/vouches", "key", "key_cap_20").wantError(t, 409, vouchCapMsg)
	if n, err := e.st.CountActiveVouches(t.Context(), store.VouchSubjectKey, "key_cap_20"); err != nil || n != 0 {
		t.Fatalf("refused vouch left %d rows (%v)", n, err)
	}
	post("/api/vouches", "key", "key_cap_3").want(t, 200) // already vouched: passes at 20
	post("/api/vouches", "box", "bob").want(t, 200)       // box vouches are outside the cap
	post("/api/vouches/revoke", "key", "key_cap_0").want(t, 200)
	fc.Advance(25 * time.Hour) // the 24-hour count (TestVouchDayCap) has run out
	post("/api/vouches", "key", "key_cap_20").want(t, 200)
	post("/api/vouches", "key", "key_cap_21").wantError(t, 409, vouchCapMsg)
	// A revoked vouch given again counts again.
	post("/api/vouches", "key", "key_cap_0").wantError(t, 409, vouchCapMsg)

	var out bytes.Buffer
	for i := range 22 {
		if err := Admin(t.Context(), e.st, []string{"vouch", "key", fmt.Sprintf("key_cap_%d", i)}, &out); err != nil {
			t.Fatalf("steward vouch %d: %v", i, err)
		}
	}
}

// TestAdminVouchCap: ct-gateway admin vouch refuses a box's 21st key vouch with the same text.
func TestAdminVouchCap(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.enroll("alice", testCard("alice-host"), "Alice Rig")
	addTestKeys(t, e, 21)
	var out bytes.Buffer
	for i := range 20 {
		if err := runAdmin(t.Context(), e.st, []string{"vouch", "key", fmt.Sprintf("key_cap_%d", i), "alice"}, &out, fc.Now); err != nil {
			t.Fatalf("vouch %d: %v", i, err)
		}
	}
	err := runAdmin(t.Context(), e.st, []string{"vouch", "key", "key_cap_20", "alice"}, &out, fc.Now)
	if err == nil || err.Error() != vouchCapMsg {
		t.Fatalf("21st admin vouch: got %v, want %q", err, vouchCapMsg)
	}
	if err := runAdmin(t.Context(), e.st, []string{"vouch", "key", "key_cap_5", "alice"}, &out, fc.Now); err != nil {
		t.Fatalf("vouching again for a vouched key at 20: %v", err)
	}
	if err := runAdmin(t.Context(), e.st, []string{"revoke-vouch", "key", "key_cap_5", "alice"}, &out, fc.Now); err != nil {
		t.Fatal(err)
	}
	fc.Advance(25 * time.Hour)
	if err := runAdmin(t.Context(), e.st, []string{"vouch", "key", "key_cap_20", "alice"}, &out, fc.Now); err != nil {
		t.Fatalf("after a revoke: %v", err)
	}
}

// TestVouchDayCap: a box gives at most 20 key vouches in 24 hours, and a vouch it revoked still
// counts. Revoking and vouching past 20 in a day is refused; once the 24 hours have run out it
// passes.
func TestVouchDayCap(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	aliceEn := e.enroll("alice", testCard("alice-host"), "Alice Rig")
	addTestKeys(t, e, 24)
	post := func(path, id string) apiResp {
		body := fmt.Sprintf(`{"subject_type":"key","subject_id":%q}`, id)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+aliceEn.ownerKey)
		return e.serve(r)
	}
	for i := range 20 {
		post("/api/vouches", fmt.Sprintf("key_cap_%d", i)).want(t, 200)
		fc.Advance(time.Minute)
	}
	post("/api/vouches/revoke", "key_cap_0").want(t, 200)
	post("/api/vouches", "key_cap_20").wantError(t, 409, vouchDayCapMsg)
	post("/api/vouches", "key_cap_0").wantError(t, 409, vouchDayCapMsg) // a revoked vouch given again counts again
	fc.Advance(23 * time.Hour)
	post("/api/vouches", "key_cap_20").wantError(t, 409, vouchDayCapMsg) // 23 h 40 min after the first
	fc.Advance(time.Hour)
	post("/api/vouches", "key_cap_20").want(t, 200) // the first vouches are over 24 h old
	if n, err := e.st.KeyVouchesGiven(t.Context(), "alice"); err != nil || n != 20 {
		t.Fatalf("alice stands behind %d key vouches (%v), want 20", n, err)
	}
	post("/api/vouches", "key_cap_21").wantError(t, 409, vouchCapMsg) // the cap of 20 that stand still holds
}

const (
	gatewayTakesVouched = "This gateway takes vouched keys and box owners only for now."
	vouchTabModel       = "stories15M-wasm" // the model of the shared tab in the tests of require-vouch
)

// vouchSwitch is a gateway for the tests of admin require-vouch: alice's open box, which serves
// every kind of work, a browser tab that alice shares, and four keys by the name of their holder.
// bob's box is enrolled and stays offline.
type vouchSwitch struct {
	*gwEnv
	alice    *fakeAgent
	tab      string
	keys     map[string]string
	clipType string // the content type of clip
	clip     []byte // a transcription request
}

func newVouchSwitch(t *testing.T) *vouchSwitch {
	t.Helper()
	e := newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.Chat = echoChat })
	card := unifiedCard("alice-host", []string{"qwen3:8b", "ltx-video", "flux-schnell", "kokoro", "whisper-1"},
		[]string{"chat", "videos", "images", "speech", "transcriptions"})
	alice, bob := e.enroll("alice", card, "Alice Rig"), e.enroll("bob", testCard("bob-host"), "Bob Rig")
	var jobs atomic.Int64
	agent := e.connectCard("alice", alice.token, true, &card)
	serveFakeAgent(t, agent, func(f proto.Frame) (int, map[string]string, [][]byte) {
		switch {
		case f.Method == http.MethodPost && f.Path == pathVideos:
			return 200, map[string]string{"Content-Type": "application/json"},
				[][]byte{fmt.Appendf(nil, `{"id":"vid_%d","status":"queued"}`, jobs.Add(1))}
		case strings.HasSuffix(f.Path, "/content"):
			return 200, map[string]string{"Content-Type": "video/mp4"}, [][]byte{[]byte("ftypmp42fake")}
		case f.Path == pathAudioSpeech:
			return 200, map[string]string{"Content-Type": "audio/mpeg"}, [][]byte{[]byte("ID3fake")}
		}
		return 200, map[string]string{"Content-Type": "application/json"},
			[][]byte{[]byte(`{"id":"vid_1","status":"completed","choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)}
	})
	tab, stop := connectTestBrowserNode(t, e, alice.ownerKey, vouchTabModel)
	t.Cleanup(stop)
	for id, label := range map[string]string{"key_stranger": "st2345", "key_friend": "fr2345"} {
		if err := e.st.InsertKey(t.Context(), store.Key{ID: id, Label: label, Hash: hashSecret("ctk_" + id), CreatedAt: e.clock.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	e.mustAdmin("vouch", "key", "key_friend")
	clipType, clip := multipartUpload(t, "whisper-1")
	return &vouchSwitch{gwEnv: e, alice: agent, tab: tab, clipType: clipType, clip: clip,
		keys: map[string]string{"stranger": "ctk_key_stranger", "friend": "ctk_key_friend",
			"the box's owner": alice.ownerKey, "another box's owner": bob.ownerKey}}
}

// set turns admin require-vouch on or off and waits until the gateway has read it.
func (v *vouchSwitch) set(on string) {
	v.t.Helper()
	v.mustAdmin("require-vouch", on)
	v.clock.Advance(capTTL)
}

func (v *vouchSwitch) call(holder, method, host, path, nodeKind string, body []byte) apiResp {
	r := httptest.NewRequestWithContext(v.t.Context(), method, path, bytes.NewReader(body))
	r.Host = host
	r.Header.Set("Content-Type", "application/json")
	if path == pathAudioTranscriptions {
		r.Header.Set("Content-Type", v.clipType)
	}
	r.Header.Set("Authorization", "Bearer "+v.keys[holder])
	if nodeKind != "" {
		r.Header.Set(headerNodeKind, nodeKind)
	}
	return v.serve(r)
}

// TestRequireVouchOnEveryRoute (#241): while admin require-vouch is on, each route that reaches a
// shared computer refuses a key without a vouch with a 403 that speaks of the gateway, and serves a
// vouched key and the owner key of any enabled box. With it off, every key gets its answer.
func TestRequireVouchOnEveryRoute(t *testing.T) {
	t.Parallel()
	v := newVouchSwitch(t)
	const apex, pool, box = "communitytokens.org", "gateway.communitytokens.org", "alice.communitytokens.org"
	job := map[string]string{} // each holder's own video job, asked for while the switch is off
	for holder := range v.keys {
		var made struct {
			ID string `json:"id"`
		}
		v.call(holder, "POST", pool, pathVideos, "", []byte(`{"model":"auto","prompt":"waves"}`)).want(t, 200).decode(t, &made)
		job[holder] = made.ID
	}
	chat, video := unifiedChatBody("qwen3:8b"), []byte(`{"model":"ltx-video","prompt":"waves"}`)
	image, speech := []byte(`{"model":"flux-schnell","prompt":"waves"}`), []byte(`{"model":"kokoro","input":"hi","voice":"af_sky"}`)
	routes := []struct {
		name, method, host, path, nodeKind string
		body                               []byte
	}{
		{"box chat", "POST", box, pathChatCompletions, "", chat},
		{"box chat, long name", "POST", "alice.gateway.communitytokens.org", pathChatCompletions, "", chat},
		{"box video", "POST", box, pathVideos, "", video},
		{"box video job", "GET", box, pathVideos + "/JOB", "", nil},
		{"box video file", "GET", box, pathVideos + "/JOB/content", "", nil},
		{"box image", "POST", box, pathImagesGenerations, "", image},
		{"box speech", "POST", box, pathAudioSpeech, "", speech},
		{"box transcription", "POST", box, pathAudioTranscriptions, "", v.clip},
		{"pool chat, auto", "POST", pool, pathChatCompletions, "", unifiedChatBody("auto")},
		{"pool chat, named model", "POST", apex, pathChatCompletions, "", chat},
		{"pool video", "POST", pool, pathVideos, "", video},
		{"pool image", "POST", pool, pathImagesGenerations, "", image},
		{"pool speech", "POST", pool, pathAudioSpeech, "", speech},
		{"pool transcription", "POST", pool, pathAudioTranscriptions, "", v.clip},
		{"pool video job", "GET", pool, pathVideos + "/JOB", "", nil},
		{"pool video file", "GET", apex, pathVideos + "/JOB/content", "", nil},
		{"pool, any kind of node", "POST", pool, pathChatCompletions, nodeKindAny, chat},
		{"pool, tabs alone", "POST", pool, pathChatCompletions, nodeKindWasmTab, unifiedChatBody("auto")},
		{"pool, a tab's model", "POST", pool, pathChatCompletions, "", unifiedChatBody("browser:auto")},
		{"a tab's own address", "POST", apex, "/api/browser-nodes/" + v.tab + pathChatCompletions, "", chat},
	}
	walk := func(phase string, on bool) {
		t.Helper()
		for _, rt := range routes {
			for holder := range v.keys {
				got := v.call(holder, rt.method, rt.host, strings.ReplaceAll(rt.path, "JOB", job[holder]), rt.nodeKind, rt.body)
				if !on || holder != "stranger" {
					if got.status != 200 {
						t.Errorf("%s, %s, %s: got %d %s, want 200", phase, rt.name, holder, got.status, got.body)
					}
					continue
				}
				want := gatewayTakesVouched + " Share your key's label, st2345, with someone who runs a box and ask them to vouch for it."
				if got.status != http.StatusForbidden || errMessage(t, string(got.body)) != want {
					t.Errorf("%s, %s, %s: got %d %s, want 403 %q", phase, rt.name, holder, got.status, got.body, want)
				}
			}
		}
	}
	walk("before", false)
	v.set("on")
	walk("on", true)
	v.set("off")
	walk("off again", false)
}

// TestRequireVouchWhilePaused (#241): when paused boxes are all that match a pool call, a key without
// a vouch gets the 403 of the switch, since a wait would not help it. A vouched key gets the 503 that
// says when a box is back, as every key does with the switch off.
func TestRequireVouchWhilePaused(t *testing.T) {
	t.Parallel()
	v := newVouchSwitch(t)
	v.alice.avail(proto.StatePaused, proto.ReasonDrain, v.clock.Now().Add(time.Hour))
	v.alice.settled(v.env, "alice")
	check := func(phase, holder, model string, status int, back string) {
		t.Helper()
		got := v.call(holder, "POST", "gateway.communitytokens.org", pathChatCompletions, "", unifiedChatBody(model))
		if got.status != status || got.hdr.Get("Retry-After") != back {
			t.Errorf("%s, %s, %s: got %d %s, Retry-After %q, want %d and %q", phase, holder, model, got.status, got.body, got.hdr.Get("Retry-After"), status, back)
		}
		if status == http.StatusForbidden && !strings.HasPrefix(errMessage(t, string(got.body)), gatewayTakesVouched) {
			t.Errorf("%s, %s, %s: got %s, want the words of the switch", phase, holder, model, got.body)
		}
	}
	for _, model := range []string{unifiedModelAuto, "qwen3:8b"} {
		check("off", "stranger", model, 503, "3600")
	}
	v.set("on") // the clock moves on by capTTL, 2 seconds
	for _, model := range []string{unifiedModelAuto, "qwen3:8b"} {
		check("on", "stranger", model, 403, "")
		check("on", "friend", model, 503, "3598")
		check("on", "the box's owner", model, 503, "3598")
	}
	check("on", "stranger", "absent:1b", 503, "")
}

// TestRequireVouchHidesThePool (#241): while the switch is on, the model lists and the pool's order
// name no computer to a key that none would answer, and name all of them to a vouched key.
func TestRequireVouchHidesThePool(t *testing.T) {
	t.Parallel()
	v := newVouchSwitch(t)
	const pool = "gateway.communitytokens.org"
	check := func(phase, holder string, shown bool) {
		t.Helper()
		for _, kind := range []string{"", nodeKindWasmTab, nodeKindAny} {
			got := v.call(holder, "GET", pool, pathModels, kind, nil).want(t, 200)
			if kind != nodeKindWasmTab && strings.Contains(string(got.body), "qwen3:8b") != shown {
				t.Errorf("%s, %s, node kind %q: box shown %v, want %v: %s", phase, holder, kind, !shown, shown, got.body)
			}
			if kind != "" && strings.Contains(string(got.body), vouchTabModel) != shown {
				t.Errorf("%s, %s, node kind %q: tab shown %v, want %v: %s", phase, holder, kind, !shown, shown, got.body)
			}
		}
		got := v.call(holder, "GET", "communitytokens.org", "/api/pool/order?kind=chat", "", nil).want(t, 200)
		if strings.Contains(string(got.body), "alice") != shown {
			t.Errorf("%s, %s: pool order names alice %v, want %v: %s", phase, holder, !shown, shown, got.body)
		}
	}
	check("off", "stranger", true)
	v.set("on")
	check("on", "stranger", false)
	check("on", "friend", true)
	check("on", "another box's owner", true)
	v.set("off")
	check("off again", "stranger", true)
}

// TestRequireVouchLeavesTheCard (#241): vouched_only on a card and on a box's status is what the
// producer declared, so the switch changes neither.
func TestRequireVouchLeavesTheCard(t *testing.T) {
	t.Parallel()
	v := newVouchSwitch(t)
	v.set("on")
	for _, at := range [][2]string{{"communitytokens.org", "/api/boxes/alice"}, {"alice.communitytokens.org", "/_/status"}} {
		var card struct {
			VouchedOnly *bool `json:"vouched_only"`
		}
		v.call("stranger", "GET", at[0], at[1], "", nil).want(t, 200).decode(t, &card)
		if card.VouchedOnly == nil || *card.VouchedOnly {
			t.Errorf("%s%s with the switch on: vouched_only %v, want false as declared", at[0], at[1], card.VouchedOnly)
		}
	}
}

// TestRequireVouchSetting (#241): admin require-vouch takes on or off alone, is stored, and reaches a
// running gateway through the read that the call limits make every capTTL, so a call adds none.
func TestRequireVouchSetting(t *testing.T) {
	t.Parallel()
	v := newVouchSwitch(t)
	chat := func() int {
		return v.call("stranger", "POST", "alice.communitytokens.org", pathChatCompletions, "", unifiedChatBody("qwen3:8b")).status
	}
	if !strings.Contains(AdminUsage, "\n  require-vouch on|off ") {
		t.Error("the usage lacks require-vouch on|off")
	}
	for _, args := range [][]string{{"require-vouch"}, {"require-vouch", "maybe"}} {
		if _, err := v.admin(args...); err == nil {
			t.Errorf("admin %q: no error", args)
		}
	}
	if got := chat(); got != 200 {
		t.Fatalf("with nothing set: %d, want 200", got)
	}
	if out := v.mustAdmin("require-vouch", "on"); out != "require-vouch on: boxes and browser tabs take vouched keys and box owners only, within 2 seconds\n" {
		t.Errorf("on prints %q", out)
	}
	if got := chat(); got != 200 {
		t.Errorf("before the next read: %d, want 200 from the cached setting", got)
	}
	v.clock.Advance(capTTL)
	if got := chat(); got != http.StatusForbidden {
		t.Errorf("after the next read: %d, want 403", got)
	}
	if on, err := NewProxy(v.hub).vouchRequired(t.Context()); err != nil || !on {
		t.Errorf("a gateway that starts again reads %v, %v, want on", on, err)
	}
	if out := v.mustAdmin("require-vouch", "off"); out != "require-vouch off: each box takes the keys its producer chose, within 2 seconds\n" {
		t.Errorf("off prints %q", out)
	}
	v.clock.Advance(capTTL)
	if got := chat(); got != 200 {
		t.Errorf("off again: %d, want 200", got)
	}
}

// TestRequireVouchUnread (#241): when the setting cannot be read the call is refused with 500 and
// reaches no computer, on its maker's read of a video job too, which spends none of the key's calls.
func TestRequireVouchUnread(t *testing.T) {
	t.Parallel()
	v := newVouchSwitch(t)
	v.call("stranger", "POST", "alice.communitytokens.org", pathVideos, "", []byte(`{"model":"ltx-video","prompt":"waves"}`)).want(t, 200)
	v.exec(`ALTER TABLE settings RENAME TO settings_away`)
	v.clock.Advance(capTTL)
	v.call("stranger", "GET", "alice.communitytokens.org", pathVideos+"/vid_1", "", nil).wantError(t, 500, "internal error")
	v.call("stranger", "POST", "alice.communitytokens.org", pathChatCompletions, "", unifiedChatBody("qwen3:8b")).wantError(t, 500, "internal error")
	v.call("stranger", "GET", "gateway.communitytokens.org", pathModels, "", nil).wantError(t, 500, "internal error")
}
