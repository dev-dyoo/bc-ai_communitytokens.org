package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// maxKeyVouchesPerBox is how many key vouches one box may give at a time, and how many it may give
// in vouchCapWindow, revoked ones included. Box vouches have no cap.
const maxKeyVouchesPerBox = 20

// vouchCapWindow is the time the daily count of key vouches covers.
const vouchCapWindow = 24 * time.Hour

// errVouchCap is the refusal for a box's key vouch past the cap: the text of the 409 and of the
// admin error.
var errVouchCap = fmt.Errorf("This box has given %d key vouches. Revoke one before giving another.", maxKeyVouchesPerBox) //nolint:staticcheck // the text is a sentence that people read

// errVouchDayCap is the refusal for a box's key vouch past the cap in vouchCapWindow.
var errVouchDayCap = fmt.Errorf("This box has given %d key vouches in the last 24 hours. Try again later.", maxKeyVouchesPerBox) //nolint:staticcheck // the text is a sentence that people read

// giveVouch records a vouch from by for (subjectType, subjectID), or restores it. A box's key vouch
// goes through the caps (store.AddKeyVouchCapped): errVouchCap answers one past 20 that stand, and
// errVouchDayCap one past 20 given in 24 hours, revoked ones included. The steward
// and box and node vouches have no cap. The admin command and POST /api/vouches both give vouches
// here.
func giveVouch(ctx context.Context, st *store.Store, subjectType, subjectID, by string, at time.Time) error {
	if subjectType != store.VouchSubjectKey || by == store.VoucherSteward {
		return st.AddVouch(ctx, subjectType, subjectID, by, at)
	}
	err := st.AddKeyVouchCapped(ctx, subjectID, by, at, maxKeyVouchesPerBox, vouchCapWindow)
	if errors.Is(err, store.ErrVouchCap) {
		return errVouchCap
	}
	if errors.Is(err, store.ErrVouchDayCap) {
		return errVouchDayCap
	}
	return err
}

type vouchReq struct {
	SubjectType string `json:"subject_type"` // "box" or "key"
	SubjectID   string `json:"subject_id"`   // box name, or key id / unique ledger label
}

type vouchResp struct {
	SubjectType string   `json:"subject_type"`
	SubjectID   string   `json:"subject_id"` // the subject as the caller named it (shownSubject)
	Voucher     string   `json:"voucher,omitempty"`
	Count       int      `json:"count"`
	Vouchers    []string `json:"vouchers"`
}

// shownSubject is the subject_id an answer carries: the box name for a box, and for a key the
// reference the caller sent, trimmed. A caller who named a key by its ledger label gets the label
// back, since a key id goes only to the operator and the key holder.
func shownSubject(subjectType, subjectID, sent string) string {
	if subjectType == store.VouchSubjectKey {
		return strings.TrimSpace(sent)
	}
	return subjectID
}

// givenVouchView is one vouch in GET /api/vouches/mine: the subject as a person names it, the box
// name or the key's label, so a row can go back to POST /api/vouches/revoke as it is.
type givenVouchView struct {
	SubjectType string    `json:"subject_type"`
	SubjectID   string    `json:"subject_id"`
	VouchedAt   time.Time `json:"vouched_at"`
}

type myVouchesResp struct {
	Voucher string           `json:"voucher"`
	Vouches []givenVouchView `json:"vouches"`
}

// authOwnerBox verifies Authorization: Bearer <key> belongs to an active, non-disabled owner key
// whose box is also enabled, returning the owner's key and box name. A consumer key gets 403.
func (g *Gateway) authOwnerBox(ctx context.Context, w http.ResponseWriter, r *http.Request) (store.Key, bool) {
	return g.authOwnerBoxAs(ctx, w, r, http.StatusForbidden)
}

// authKey returns the enabled key that Authorization: Bearer <key> names, consumer or owner. A
// missing, unknown or disabled key gets 401 "invalid key"; a failed lookup gets 500, logged as
// what.
func (g *Gateway) authKey(ctx context.Context, w http.ResponseWriter, r *http.Request, what string) (store.Key, bool) {
	raw, ok := bearer(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid key")
		return store.Key{}, false
	}
	k, err := g.st.KeyByHash(ctx, hashSecret(raw))
	if errors.Is(err, store.ErrNoRows) || (err == nil && k.Disabled) {
		writeError(w, http.StatusUnauthorized, "invalid key")
		return store.Key{}, false
	}
	if err == nil && k.IsExpired(g.now()) {
		writeError(w, http.StatusUnauthorized, errMsgSessionEnded)
		return store.Key{}, false
	}
	if err != nil {
		internalError(w, what, err)
		return store.Key{}, false
	}
	return k, true
}

// authOwnerBoxAs is authOwnerBox answering notOwner to a key that holds no box.
func (g *Gateway) authOwnerBoxAs(ctx context.Context, w http.ResponseWriter, r *http.Request, notOwner int) (store.Key, bool) {
	k, ok := g.authKey(ctx, w, r, "vouch auth")
	if !ok {
		return store.Key{}, false
	}
	if k.OwnerBox == "" {
		writeError(w, notOwner, "only an enrolled box owner key can vouch")
		return store.Key{}, false
	}
	if k.OwnerBox == store.VoucherSteward {
		writeError(w, http.StatusForbidden, "reserved voucher name")
		return store.Key{}, false
	}
	b, err := g.st.GetBox(ctx, k.OwnerBox)
	if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
		writeError(w, http.StatusForbidden, "box is disabled")
		return store.Key{}, false
	}
	if err != nil {
		internalError(w, "vouch owner box", err)
		return store.Key{}, false
	}
	return k, true
}

// resolveVouchSubject validates (subjectType, rawID) and returns the canonical subjectID
// stored in the vouches table. On failure it writes the HTTP error response and returns ok=false.
// For publicRead (unauthenticated GET /api/vouches), disabled keys answer 404 (matching disabled
// boxes) to avoid acting as a disabled-key oracle.
func (g *Gateway) resolveVouchSubject(ctx context.Context, w http.ResponseWriter, subjectType, rawID string, publicRead bool) (string, bool) {
	id := strings.TrimSpace(rawID)
	switch subjectType {
	case store.VouchSubjectBox:
		if !validBoxName(id) {
			writeError(w, http.StatusBadRequest, "invalid box name")
			return "", false
		}
		b, err := g.st.GetBox(ctx, id)
		if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
			writeError(w, http.StatusNotFound, "unknown box")
			return "", false
		}
		if err != nil {
			internalError(w, "resolve vouch box", err)
			return "", false
		}
		return b.Name, true
	case store.VouchSubjectKey:
		if id == "" || len(id) > 64 {
			writeError(w, http.StatusBadRequest, "key id or label is required")
			return "", false
		}
		k, err := g.st.ResolveKeyRef(ctx, id)
		if errors.Is(err, store.ErrNoRows) {
			writeError(w, http.StatusNotFound, "unknown key")
			return "", false
		}
		if errors.Is(err, store.ErrAmbiguousKey) {
			writeError(w, http.StatusBadRequest, err.Error())
			return "", false
		}
		if err != nil {
			internalError(w, "resolve vouch key", err)
			return "", false
		}
		if k.Disabled || k.IsExpired(g.now()) {
			if publicRead {
				writeError(w, http.StatusNotFound, "unknown key")
			} else if k.Disabled {
				writeError(w, http.StatusBadRequest, "key is disabled")
			} else {
				writeError(w, http.StatusBadRequest, "key has expired")
			}
			return "", false
		}
		return k.ID, true
	default:
		writeError(w, http.StatusBadRequest, `subject_type must be "box" or "key"`)
		return "", false
	}
}

// addVouch lets an active box owner vouch for another box or a consumer key (POST /api/vouches).
func (g *Gateway) addVouch(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	owner, ok := g.authOwnerBox(sctx, w, r)
	if !ok {
		return
	}
	var req vouchReq
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	stType := strings.TrimSpace(req.SubjectType)
	subID, ok := g.resolveVouchSubject(sctx, w, stType, req.SubjectID, false)
	if !ok {
		return
	}
	if stType == store.VouchSubjectBox && subID == owner.OwnerBox {
		writeError(w, http.StatusBadRequest, "cannot vouch for your own box")
		return
	}
	if stType == store.VouchSubjectKey && subID == owner.ID {
		writeError(w, http.StatusBadRequest, "cannot vouch for your own key")
		return
	}
	err := giveVouch(sctx, g.st, stType, subID, owner.OwnerBox, g.now().UTC())
	if errors.Is(err, errVouchCap) || errors.Is(err, errVouchDayCap) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		internalError(w, "add vouch", err)
		return
	}
	if stType == store.VouchSubjectBox {
		g.invalidateCardAgg(subID)
	}
	vouchers, err := g.st.ActiveVouchers(sctx, stType, subID)
	if err != nil {
		internalError(w, "list vouchers", err)
		return
	}
	writeJSON(w, http.StatusOK, vouchResp{
		SubjectType: stType,
		SubjectID:   shownSubject(stType, subID, req.SubjectID),
		Voucher:     owner.OwnerBox,
		Count:       len(vouchers),
		Vouchers:    vouchers,
	})
}

// revokeVouch lets a box owner revoke their active vouch (POST /api/vouches/revoke).
func (g *Gateway) revokeVouch(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	owner, ok := g.authOwnerBox(sctx, w, r)
	if !ok {
		return
	}
	var req vouchReq
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	stType := strings.TrimSpace(req.SubjectType)
	subID, ok := g.resolveVouchSubject(sctx, w, stType, req.SubjectID, false)
	if !ok {
		return
	}
	err := g.st.RevokeVouch(sctx, stType, subID, owner.OwnerBox, g.now().UTC())
	if errors.Is(err, store.ErrNoRows) {
		writeError(w, http.StatusNotFound, "vouch not found")
		return
	}
	if err != nil {
		internalError(w, "revoke vouch", err)
		return
	}
	if stType == store.VouchSubjectBox {
		g.invalidateCardAgg(subID)
	}
	vouchers, err := g.st.ActiveVouchers(sctx, stType, subID)
	if err != nil {
		internalError(w, "list vouchers", err)
		return
	}
	writeJSON(w, http.StatusOK, vouchResp{
		SubjectType: stType,
		SubjectID:   shownSubject(stType, subID, req.SubjectID),
		Voucher:     owner.OwnerBox,
		Count:       len(vouchers),
		Vouchers:    vouchers,
	})
}

// myVouches answers a box owner with the vouches their box has given that stand (GET
// /api/vouches/mine). A key is named by its label: a key id goes only to the operator and the key
// holder. The list holds only the owner's own vouches, so the caller proves the owner key first; a
// consumer key gets 401, as it is no credential for this list.
func (g *Gateway) myVouches(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	owner, ok := g.authOwnerBoxAs(sctx, w, r, http.StatusUnauthorized)
	if !ok {
		return
	}
	given, err := g.st.VouchesGiven(sctx, owner.OwnerBox)
	if err != nil {
		internalError(w, "list given vouches", err)
		return
	}
	out := myVouchesResp{Voucher: owner.OwnerBox, Vouches: []givenVouchView{}}
	for _, v := range given {
		out.Vouches = append(out.Vouches, givenVouchView{SubjectType: v.SubjectType, SubjectID: v.Shown, VouchedAt: v.VouchedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// getVouches returns the public active vouchers (box names and steward only) for a box or key.
func (g *Gateway) getVouches(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	stType := strings.TrimSpace(r.URL.Query().Get("subject_type"))
	rawID := strings.TrimSpace(r.URL.Query().Get("subject_id"))
	subID, ok := g.resolveVouchSubject(sctx, w, stType, rawID, true)
	if !ok {
		return
	}
	vouchers, err := g.st.ActiveVouchers(sctx, stType, subID)
	if err != nil {
		internalError(w, "list vouchers", err)
		return
	}
	writeJSON(w, http.StatusOK, vouchResp{
		SubjectType: stType,
		SubjectID:   shownSubject(stType, subID, rawID),
		Count:       len(vouchers),
		Vouchers:    vouchers,
	})
}

// callerAccess decides which shared computers one caller may use, for one request. Every route that
// sends a call to a box or a browser tab, or tells a key which ones it can call, asks mayCall, so
// admin require-vouch holds on all of them. It reads the switch and the key's trust at most once.
type callerAccess struct {
	p     *Proxy
	key   store.Key
	asked bool // everyone is read
	// everyone says that admin require-vouch is on, so that every computer takes vouched keys and
	// box owners only.
	everyone bool
	checked  bool // trust is read
	trust    keyTrust
}

func (p *Proxy) accessOf(key store.Key) *callerAccess { return &callerAccess{p: p, key: key} }

// mayCall reports whether the caller may call box, whose producer declared vouchedOnly; box is ""
// for a browser tab. A computer that takes vouched keys only is open to its own owner and to any key
// that keyTrustOf trusts. An error leaves the question open, and the caller refuses the call.
func (ca *callerAccess) mayCall(ctx context.Context, box string, vouchedOnly bool) (bool, error) {
	if !ca.asked {
		on, err := ca.p.vouchRequired(ctx)
		if err != nil {
			return false, err
		}
		ca.everyone, ca.asked = on, true
	}
	if !vouchedOnly && !ca.everyone || box != "" && ca.key.OwnerBox == box {
		return true, nil
	}
	if !ca.checked {
		trust, err := keyTrustOf(ctx, ca.p.st, ca.key)
		if err != nil {
			return false, err
		}
		ca.trust, ca.checked = trust, true
	}
	return ca.trust != trustNone, nil
}

// refusal is the 403 for a caller that mayCall turned away. While admin require-vouch is on it
// speaks of the gateway, since another box would refuse the key too.
func (ca *callerAccess) refusal() string {
	if ca.everyone {
		return "This gateway takes vouched keys and box owners only for now. " + askForVouch(ca.key.Label)
	}
	return notVouched(ca.key.Label)
}

// notVouched is the 403 a vouched-only box gives a caller without a vouch.
func notVouched(label string) string {
	return "This box takes vouched keys and box owners only. " + askForVouch(label)
}

// askForVouch says how to get vouched. It names the caller's key label, which the ledger shows
// anyway; the key never comes back.
func askForVouch(label string) string {
	share := "Share your key's label"
	if label != "" {
		share += ", " + label + ","
	}
	return share + " with someone who runs a box and ask them to vouch for it."
}

// keyTrust is how far a key is trusted by the vouch gates: the boxes and browser tabs that take
// vouched keys only (callerAccess), sharing a tab, the showcase and the tool permission chain.
type keyTrust int

const (
	trustNone    keyTrust = iota
	trustOwner            // the owner key of an enabled box
	trustVouched          // a key with at least one vouch that counts
)

// keyTrustOf reads key's trust from the store on every call. The owner key of an enabled box is
// trustOwner. Any other key, the owner of a disabled or missing box included, is trustVouched when
// it holds a vouch that counts (store.CountActiveVouches) and trustNone otherwise. It reads
// key.OwnerBox and key.ID alone: the caller has already turned away a disabled key.
func keyTrustOf(ctx context.Context, st *store.Store, key store.Key) (keyTrust, error) {
	if key.OwnerBox != "" {
		b, err := st.GetBox(ctx, key.OwnerBox)
		if err == nil && !b.Disabled {
			return trustOwner, nil
		}
		if err != nil && !errors.Is(err, store.ErrNoRows) {
			return trustNone, err
		}
	}
	n, err := st.CountActiveVouches(ctx, store.VouchSubjectKey, key.ID)
	if err != nil {
		return trustNone, err
	}
	if n > 0 {
		return trustVouched, nil
	}
	return trustNone, nil
}
