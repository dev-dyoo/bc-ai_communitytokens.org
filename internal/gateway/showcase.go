package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

const (
	maxShowcaseHTML    = 25 << 20 // one page with its pictures, video and sound; its readers share one copy in memory (ADR 0064, ADR 0102)
	maxShowcaseBody    = 30 << 20 // JSON envelope around HTML
	showcaseMinGap     = 5 * time.Second
	maxShowcaseTitle   = 80
	maxShowcaseSummary = 200
	maxShowcaseModel   = 64
	maxShowcaseRole    = 24
	maxShowcaseNodes   = 24

	// showcasePreviewCSP locks every published HTML portfolio inside a full browser sandbox with
	// zero JavaScript execution, zero external network access, and an opaque origin so untrusted
	// model-generated HTML can never run code on or read cookies/storage from the gateway domain.
	// Pictures, video and sound load only from data: URLs inside the page (ADR 0064).
	showcasePreviewCSP = "sandbox; default-src 'none'; img-src data:; media-src data:; style-src 'unsafe-inline'; " +
		"font-src 'none'; script-src 'none'; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
)

var showcaseSlugRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func validShowcaseSlug(s string) bool {
	return len(s) >= 3 && len(s) <= 40 && showcaseSlugRE.MatchString(s)
}

// showcaseNode records one community box (with optional model and role) that contributed to a
// showcase build.
type showcaseNode struct {
	Box   string `json:"box"`
	Model string `json:"model,omitempty"`
	Role  string `json:"role,omitempty"`
}

// showcaseMeta is the public metadata for one published community build on GET /api/showcase.
type showcaseMeta struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Summary     string         `json:"summary,omitempty"`
	OwnerBox    string         `json:"owner_box,omitempty"`
	Publisher   string         `json:"publisher,omitempty"`
	Nodes       []showcaseNode `json:"nodes,omitempty"`
	CodeBox     string         `json:"code_box,omitempty"`
	CodeModel   string         `json:"code_model,omitempty"`
	ImageBox    string         `json:"image_box,omitempty"`
	ImageModel  string         `json:"image_model,omitempty"`
	ItemCount   int            `json:"item_count"`
	UpdatedAt   time.Time      `json:"updated_at"`
	PreviewURL  string         `json:"preview_url"`
	DownloadURL string         `json:"download_url"`
}

// authShowcasePublisher accepts any active box owner key (whose box is enabled) OR any active
// peer-vouched consumer API key, so actual Community Tokens API users can publish portfolios
// using the same single CT_API_KEY they use for /v1/chat/completions and /v1/images/generations.
func (g *Gateway) authShowcasePublisher(ctx context.Context, w http.ResponseWriter, r *http.Request) (ownerID, ownerBox, publisher string, ok bool) {
	k, ok := g.authKey(ctx, w, r, "showcase auth")
	if !ok {
		return "", "", "", false
	}
	trust, terr := keyTrustOf(ctx, g.st, k)
	if terr != nil {
		internalError(w, "showcase trust check", terr)
		return "", "", "", false
	}
	if trust == trustOwner {
		return store.ShowcaseOwnerBox + k.OwnerBox, k.OwnerBox, k.OwnerBox, true
	}
	if k.OwnerBox != "" {
		// The owner key of a disabled or missing box publishes nothing, whatever vouches it holds.
		writeError(w, http.StatusForbidden, "box is disabled")
		return "", "", "", false
	}
	if trust == trustNone {
		writeError(w, http.StatusForbidden, "Publishing to /showcase requires a box owner key or a community-vouched API key. "+notVouched(k.Label))
		return "", "", "", false
	}
	pub := k.Label
	if pub == "" {
		pub = "vouched-key"
	}
	return store.ShowcaseOwnerKey + k.ID, "", pub, true
}

// showcaseState holds per-publisher rate-limit timestamps; published portfolios persist in SQLite.
type showcaseState struct {
	mu     sync.Mutex
	lastBy map[string]time.Time // ownerID -> last publish time
}

func showcaseNodesOf(sc store.Showcase) []showcaseNode {
	if sc.NodesJSON != "" {
		var nodes []showcaseNode
		if json.Unmarshal([]byte(sc.NodesJSON), &nodes) == nil && len(nodes) > 0 {
			return nodes
		}
	}
	var out []showcaseNode
	if sc.CodeBox != "" {
		out = append(out, showcaseNode{Box: sc.CodeBox, Model: sc.CodeModel, Role: "code"})
	}
	if sc.ImageBox != "" {
		out = append(out, showcaseNode{Box: sc.ImageBox, Model: sc.ImageModel, Role: "images"})
	}
	return out
}

func showcaseMetaOf(sc store.Showcase) showcaseMeta {
	return showcaseMeta{
		ID:          sc.ID,
		Title:       sc.Title,
		Summary:     sc.Summary,
		OwnerBox:    sc.OwnerBox,
		Publisher:   sc.Publisher,
		Nodes:       showcaseNodesOf(sc),
		CodeBox:     sc.CodeBox,
		CodeModel:   sc.CodeModel,
		ImageBox:    sc.ImageBox,
		ImageModel:  sc.ImageModel,
		ItemCount:   sc.ItemCount,
		UpdatedAt:   sc.UpdatedAt,
		PreviewURL:  "/api/showcase/" + sc.ID + "/preview",
		DownloadURL: "/api/showcase/" + sc.ID + "/download",
	}
}

func (g *Gateway) listShowcase(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	rows, err := g.st.ListShowcases(sctx)
	if err != nil {
		internalError(w, "list showcase", err)
		return
	}
	out := make([]showcaseMeta, len(rows))
	for i, sc := range rows {
		out[i] = showcaseMetaOf(sc)
	}
	writeJSON(w, http.StatusOK, out)
}

// postShowcase publishes or updates a multi-node community portfolio (POST /api/showcase).
// Requires an active enrolled box owner key or a peer-vouched consumer API key.
func (g *Gateway) postShowcase(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	if _, _, _, ok := g.authShowcasePublisher(sctx, w, r); !ok || !g.diskHasRoom(w, "no new showcase page") { // before the body is read
		return
	}
	var req struct {
		Slug       string         `json:"slug"`
		Title      string         `json:"title"`
		Summary    string         `json:"summary"`
		Nodes      []showcaseNode `json:"nodes"`
		CodeBox    string         `json:"code_box"`
		CodeModel  string         `json:"code_model"`
		ImageBox   string         `json:"image_box"`
		ImageModel string         `json:"image_model"`
		ItemCount  int            `json:"item_count"`
		HTML       string         `json:"html"`
	}
	if !decodeJSON(w, r, maxShowcaseBody, &req) {
		return
	}
	// The body may take minutes to arrive, and the key can lose its box or its vouch meanwhile.
	ownerID, ownerBox, publisher, ok := g.authShowcasePublisher(sctx, w, r)
	if !ok {
		return
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if slug == "" {
		base := ownerBox
		if base == "" {
			base = "community"
		}
		slug = base + "-portfolio"
	}
	if !validShowcaseSlug(slug) {
		writeError(w, http.StatusBadRequest, "slug must be 3 to 40 lowercase letters, digits or hyphens")
		return
	}
	title := cleanBanterText(req.Title, maxShowcaseTitle)
	if title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	summary := cleanBanterText(req.Summary, maxShowcaseSummary)
	html := strings.TrimSpace(req.HTML)
	if html == "" {
		writeError(w, http.StatusBadRequest, "html is required")
		return
	}
	if len(html) > maxShowcaseHTML {
		writeError(w, http.StatusRequestEntityTooLarge, "html exceeds 25 MiB limit")
		return
	}
	codeBox := strings.ToLower(strings.TrimSpace(req.CodeBox))
	if codeBox != "" && !validBoxName(codeBox) {
		writeError(w, http.StatusBadRequest, "invalid code_box name")
		return
	}
	imageBox := strings.ToLower(strings.TrimSpace(req.ImageBox))
	if imageBox != "" && !validBoxName(imageBox) {
		writeError(w, http.StatusBadRequest, "invalid image_box name")
		return
	}
	var nodesJSON string
	if len(req.Nodes) > 0 {
		if len(req.Nodes) > maxShowcaseNodes {
			writeError(w, http.StatusBadRequest, "too many showcase nodes")
			return
		}
		cleaned := make([]showcaseNode, 0, len(req.Nodes))
		for _, n := range req.Nodes {
			box := strings.ToLower(strings.TrimSpace(n.Box))
			if !validBoxName(box) {
				writeError(w, http.StatusBadRequest, "invalid node box name")
				return
			}
			cleaned = append(cleaned, showcaseNode{
				Box:   box,
				Model: cleanBanterText(n.Model, maxShowcaseModel),
				Role:  cleanBanterText(n.Role, maxShowcaseRole),
			})
		}
		if b, err := json.Marshal(cleaned); err == nil {
			nodesJSON = string(b)
		}
	}
	itemCount := req.ItemCount
	if itemCount < 0 {
		itemCount = 0
	}
	now := g.now().UTC()

	g.showcase.mu.Lock()
	if g.showcase.lastBy == nil {
		g.showcase.lastBy = map[string]time.Time{}
	}
	if prev, seen := g.showcase.lastBy[ownerID]; seen && now.Sub(prev) < showcaseMinGap {
		g.showcase.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "slow down: wait 5 seconds between showcase updates")
		return
	}
	g.showcase.mu.Unlock()

	sc := store.Showcase{
		ID:         slug,
		OwnerID:    ownerID,
		OwnerBox:   ownerBox,
		Publisher:  publisher,
		Title:      title,
		Summary:    summary,
		CodeBox:    codeBox,
		CodeModel:  cleanBanterText(req.CodeModel, maxShowcaseModel),
		ImageBox:   imageBox,
		ImageModel: cleanBanterText(req.ImageModel, maxShowcaseModel),
		NodesJSON:  nodesJSON,
		ItemCount:  itemCount,
		UpdatedAt:  now,
		HTML:       html,
	}
	room, err := showcaseRoom(sctx, g.st)
	if err != nil {
		internalError(w, "showcase totals", err)
		return
	}
	if !g.diskHasRoom(w, "no new showcase page") { // the body may have taken minutes
		return
	}
	switch err := g.st.PublishShowcase(sctx, sc, room); {
	case errors.Is(err, store.ErrShowcaseOwner):
		writeError(w, http.StatusForbidden, "that showcase slug belongs to another publisher")
		return
	case errors.Is(err, store.ErrShowcasePublisherFull):
		writeError(w, http.StatusInsufficientStorage, fmt.Sprintf("your showcase pages may hold %d MiB together, and this one would bring them past it: "+
			"publish it under the slug of an older page of yours to replace that one, or ask the gateway's steward for more room", room.Publisher>>20))
		return
	case errors.Is(err, store.ErrShowcaseGatewayFull):
		writeError(w, http.StatusInsufficientStorage, fmt.Sprintf("the showcase pages of this gateway may hold %d MiB together, and this one would bring them past it: "+
			"a page in place of an older one of yours that is as large still goes in, and the gateway's steward can make more room", room.Gateway>>20))
		return
	case err != nil:
		internalError(w, "save showcase", err)
		return
	}

	g.showcase.mu.Lock()
	g.showcase.lastBy[ownerID] = now
	g.showcase.mu.Unlock()

	writeJSON(w, http.StatusOK, showcaseMetaOf(sc))
}

// findShowcase returns the page that r asks for, and what to call when it is sent, or answers and reports false.
func (g *Gateway) findShowcase(w http.ResponseWriter, r *http.Request) (store.Showcase, func(), bool) {
	sc, done, err := g.openPage(context.WithoutCancel(r.Context()), r, r.PathValue("id"))
	switch {
	case errors.Is(err, errHeldFull):
		heldFull(w)
	case err != nil:
		writeError(w, http.StatusNotFound, "unknown showcase")
	default:
		return sc, done, true
	}
	return sc, nil, false
}

// previewShowcase serves a published portfolio's HTML inside a strict non-script browser sandbox.
func (g *Gateway) previewShowcase(w http.ResponseWriter, r *http.Request) {
	sc, done, ok := g.findShowcase(w, r)
	if !ok {
		return
	}
	defer done()
	hd := w.Header()
	hd.Set("Content-Security-Policy", showcasePreviewCSP)
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	sendPage(g.steady(w), sc.HTML)
}

// downloadShowcase serves a published portfolio's self-contained HTML file as a download attachment.
func (g *Gateway) downloadShowcase(w http.ResponseWriter, r *http.Request) {
	sc, done, ok := g.findShowcase(w, r)
	if !ok {
		return
	}
	defer done()
	hd := w.Header()
	hd.Set("Content-Security-Policy", showcasePreviewCSP)
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Content-Disposition", `attachment; filename="`+sc.ID+`.html"`)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	sendPage(g.steady(w), sc.HTML)
}
