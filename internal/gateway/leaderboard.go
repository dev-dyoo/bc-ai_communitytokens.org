package gateway

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/store"
)

// The Community Leaderboard: the Hall of Fame of founding players and the Top Contributors board.
// A founding player is an enrolled box that holds Genesis Member, in the order the boxes enrolled.
// A contributor is a box ranked by the calls that count toward its badges (the ledger's 2xx rows
// that are not test rows and not made with the box's own owner key), then by the tokens those calls
// served. Test boxes and disabled boxes are on neither board.

const (
	// maxTitle is the longest title the admin can set, in characters.
	maxTitle = 24
	// minSlots is how many rows the Hall of Fame shows at least; rows with no box read "Awaiting player".
	minSlots = 7
	// topContributors is how many boxes the contributor board holds.
	topContributors = 10
	genesisBadge    = "genesis-member"
)

// classOrder is the badges a player's class comes from, highest first, when the admin set no title.
var classOrder = []string{"public-ai-supporter", "network-node", "compute-provider", "gpu-contributor", genesisBadge}

// leaderboardView is /api/leaderboard. Founding holds a row for each founding box, in enrollment
// order; Slots is how many rows the Hall of Fame shows, at least seven. RecruitmentOpen is true until
// the Genesis deadline, the end of the date Genesis Member's rule names, Vancouver time.
type leaderboardView struct {
	Founding        []foundingRow    `json:"founding"`
	Contributors    []contributorRow `json:"contributors"`
	FoundingCount   int              `json:"founding_count"`
	Slots           int              `json:"slots"`
	RecruitmentOpen bool             `json:"recruitment_open"`
}

// foundingRow is one founding player. DisplayName is what the producer entered at enrollment, ""
// when none; Class is the admin's title or the box's highest badge; Badges are the box's badges in
// award order, each with its 24×24 icon.
type foundingRow struct {
	Rank        int           `json:"rank"`
	Box         string        `json:"box"`
	DisplayName string        `json:"display_name"`
	Class       string        `json:"class"`
	Badges      []leaderBadge `json:"badges"`
	EnrolledAt  time.Time     `json:"enrolled_at"`
}

type leaderBadge struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
	// ShowOrder is the badge's place when a row has room for a few (badges.ShowOrder).
	ShowOrder int `json:"show_order"`
	// Shield is the small picture of the badge's artwork, set only for a badge that has one.
	Shield *pictureView `json:"shield,omitempty"`
}

// contributorRow is one box on the contributor board.
type contributorRow struct {
	Rank        int     `json:"rank"`
	Box         string  `json:"box"`
	DisplayName string  `json:"display_name"`
	Calls       int     `json:"calls"`
	Tokens      int64   `json:"tokens"`
	HoursOnline float64 `json:"hours_online"` // connected time, an open connection counted to now, to a tenth of an hour
}

// iconImage is where web/ serves a badge icon: the 24×24 file.
func iconImage(icon string) string { return "/img/icons/" + icon + "-24.png" }

func (g *Gateway) serveLeaderboard(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	b, err := g.leaderboardBody(sctx)
	if err != nil {
		internalError(w, "leaderboard", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// leaderboardBody returns the cached board, computing it when the cache is older than statsTTL, as
// statsBody does.
func (g *Gateway) leaderboardBody(ctx context.Context) ([]byte, error) {
	c := &g.board
	c.mu.Lock()
	defer c.mu.Unlock()
	now := g.now()
	if c.body != nil && !now.Before(c.at) && now.Sub(c.at) < statsTTL {
		return c.body, nil
	}
	v, err := g.computeLeaderboard(ctx, now)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	c.body, c.at = append(b, '\n'), now
	c.computed++
	return c.body, nil
}

func (g *Gateway) computeLeaderboard(ctx context.Context, now time.Time) (leaderboardView, error) {
	v := leaderboardView{Founding: []foundingRow{}, Contributors: []contributorRow{}}
	boxes, err := g.st.ListBoxes(ctx)
	if err != nil {
		return v, err
	}
	awards, err := g.st.AwardsAll(ctx)
	if err != nil {
		return v, err
	}
	totals, err := g.st.CountedTotals(ctx)
	if err != nil {
		return v, err
	}
	conns, err := g.st.ConnectionStats(ctx, now)
	if err != nil {
		return v, err
	}
	if gb, ok := badges.Get(genesisBadge); ok {
		v.RecruitmentOpen = now.Before(dayAfter(gb.Params))
	}
	var shown []store.Box
	for _, b := range boxes {
		if !b.Disabled && !isTest(b.Name) {
			shown = append(shown, b)
		}
	}
	slices.SortStableFunc(shown, func(a, b store.Box) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	for _, b := range shown {
		held := leaderBadges(awards[b.Name])
		if !slices.ContainsFunc(held, func(h leaderBadge) bool { return h.ID == genesisBadge }) {
			continue
		}
		v.Founding = append(v.Founding, foundingRow{Rank: len(v.Founding) + 1, Box: b.Name, DisplayName: b.DisplayName,
			Class: playerClass(b.Title, held), Badges: held, EnrolledAt: b.CreatedAt.UTC()})
	}
	v.FoundingCount = len(v.Founding)
	v.Slots = max(minSlots, v.FoundingCount)

	for _, b := range shown {
		t, ok := totals[b.Name]
		if !ok || t.Calls < 1 {
			continue
		}
		hours := math.Round(conns[b.Name].Online.Hours()*10) / 10
		v.Contributors = append(v.Contributors, contributorRow{Box: b.Name, DisplayName: b.DisplayName, Calls: t.Calls,
			Tokens: t.Tokens, HoursOnline: hours})
	}
	slices.SortStableFunc(v.Contributors, func(a, b contributorRow) int {
		if a.Calls != b.Calls {
			return b.Calls - a.Calls
		}
		if a.Tokens != b.Tokens {
			if a.Tokens > b.Tokens {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Box, b.Box)
	})
	if len(v.Contributors) > topContributors {
		v.Contributors = v.Contributors[:topContributors]
	}
	for i := range v.Contributors {
		v.Contributors[i].Rank = i + 1
	}
	return v, nil
}

// leaderBadges is the badges a box holds in award order, each the manifest still lists.
func leaderBadges(as []store.Award) []leaderBadge {
	out := []leaderBadge{}
	for _, a := range as {
		if b, ok := badges.Get(a.Badge); ok {
			out = append(out, leaderBadge{ID: b.ID, Label: b.Label, Icon: iconImage(b.Icon), ShowOrder: badges.ShowOrder(b.ID),
				Shield: pictureOf(b.Shield, b.Label)})
		}
	}
	return out
}

// playerClass is the title the admin set, else the label of the highest badge in classOrder the box
// holds, else "".
func playerClass(title string, held []leaderBadge) string {
	if title != "" {
		return title
	}
	for _, id := range classOrder {
		if i := slices.IndexFunc(held, func(h leaderBadge) bool { return h.ID == id }); i >= 0 {
			return held[i].Label
		}
	}
	return ""
}
