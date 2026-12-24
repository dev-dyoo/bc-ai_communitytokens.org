// Package badges is the badge library. Its manifest, badges.json, is compiled in: for each badge
// the id, the label and the one or two lines it is set in, the icon and theme its 88×31 image
// draws, whether a rule or an admin awards it, the sentence that says how it is earned, and the
// parameters of its rule. tools/cmd/badges composes the images in web/img/badges from the same
// file.
package badges

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The kinds of badge. The gateway awards a rule badge when the records show its rule was met; the
// Foundation grants an admin badge over SSH.
const (
	KindRule  = "rule"
	KindAdmin = "admin"
)

// The uses of supplied art. A badge's art is its whole 88×31 image scaled from the source
// (ArtBadge), or a mark the composer draws at the left of a composed badge in place of an icon
// (ArtMark).
const (
	ArtBadge = "badge"
	ArtMark  = "mark"
)

// Art names the supplied artwork a badge's image is made from: a file under tools/art/src, from the
// repository root, and how the composer uses it.
type Art struct {
	Src string `json:"src"`
	Use string `json:"use"`
}

// Picture is a large picture of a badge's artwork in web/img/badges/art, named without its scale
// or extension: <name>.png and <name>.webp at the size here, and <name>@2x.png and <name>@2x.webp at
// twice it.
type Picture struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// ArtAlt is the words a picture of the artwork called name shows, for its alt text: the emblem's
// own words are "EoW".
func ArtAlt(name string) string {
	if name == "eow-emblem" {
		return "EoW"
	}
	if b, ok := Get(name); ok {
		return b.Label
	}
	return ""
}

// Badge is one entry of the manifest. Art, Picture and Shield are set only on a badge with supplied
// artwork: Picture is the large picture the badges page shows beside it, and Shield the small one
// the leaderboard shows beside a player who holds it.
type Badge struct {
	ID        string         `json:"id"`
	Label     string         `json:"label"`
	Lines     []string       `json:"lines"`
	Icon      string         `json:"icon"`
	Theme     string         `json:"theme"`
	Kind      string         `json:"kind"`
	HowEarned string         `json:"how_earned"`
	Params    map[string]int `json:"params"`
	Art       *Art           `json:"art,omitempty"`
	Picture   *Picture       `json:"picture,omitempty"`
	Shield    *Picture       `json:"shield,omitempty"`
}

//go:embed badges.json
var manifestJSON []byte

// manifest is the parsed manifest, in its order. Callers get copies.
var manifest = mustParse(manifestJSON)

var idPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// All returns every badge in manifest order.
func All() []Badge {
	out := make([]Badge, len(manifest))
	for i, b := range manifest {
		out[i] = b.clone()
	}
	return out
}

// Get returns the badge with the id, and whether there is one.
func Get(id string) (Badge, bool) {
	for _, b := range manifest {
		if b.ID == id {
			return b.clone(), true
		}
	}
	return Badge{}, false
}

// showOrder is which badges a page keeps when a box holds more than it has room for, first to last:
// the Foundation's, Genesis Member, then the hardest to come by. A badge that another on the same
// count goes beyond, such as the 100th call beside the 1,000th, comes after it.
var showOrder = []string{
	"eow-founder", "eow-member", "community-builder", "genesis-member",
	"growth-ambassador", "network-weaver", "seed-recruiter", "ai-worker",
	"uptime-hero", "speed-tuner", "clean-streak",
	"multi-gpu-operator", "memory-contributor", "video-generator", "image-generator", "voice-generator", "transcribe-bot",
	"cuda-runner", "public-ai-supporter", "network-node", "friend-bringer", "gpu-contributor", "compute-provider",
}

// ShowOrder returns the badge's place in showOrder, from 1; 0 for an id it lacks.
func ShowOrder(id string) int { return slices.Index(showOrder, id) + 1 }

func (b Badge) clone() Badge {
	b.Lines = slices.Clone(b.Lines)
	b.Params = maps.Clone(b.Params)
	if b.Art != nil {
		a := *b.Art
		b.Art = &a
	}
	for _, p := range []**Picture{&b.Picture, &b.Shield} {
		if *p != nil {
			c := **p
			*p = &c
		}
	}
	return b
}

func mustParse(data []byte) []Badge {
	all, err := parse(data)
	if err != nil {
		panic("badges.json: " + err.Error()) // compiled in, so TestManifest fails before any build ships
	}
	return all
}

// parse reads a manifest and refuses one the gateway cannot trust: unknown fields, a repeated or
// malformed id, a kind other than rule or admin, lines that do not set the label in one or two,
// a missing icon, theme or sentence, or parameters on an admin badge, which has no rule.
func parse(data []byte) ([]Badge, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var all []Badge
	if err := dec.Decode(&all); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data follows the list")
	}
	if len(all) == 0 {
		return nil, errors.New("the list is empty")
	}
	seen := map[string]bool{}
	for _, b := range all {
		switch {
		case !idPattern.MatchString(b.ID) || seen[b.ID]:
			return nil, fmt.Errorf("id %q is malformed or repeated", b.ID)
		case b.Kind != KindRule && b.Kind != KindAdmin:
			return nil, fmt.Errorf("%s: kind %q, want %q or %q", b.ID, b.Kind, KindRule, KindAdmin)
		case len(b.Lines) < 1 || len(b.Lines) > 2 || slices.Contains(b.Lines, "") || strings.Join(b.Lines, " ") != b.Label:
			return nil, fmt.Errorf("%s: lines %q do not set the label %q in one or two lines", b.ID, b.Lines, b.Label)
		case b.Icon == "" || b.Theme == "" || b.HowEarned == "":
			return nil, fmt.Errorf("%s: an icon, a theme and a how-earned sentence are required", b.ID)
		case b.Kind == KindAdmin && len(b.Params) > 0:
			return nil, fmt.Errorf("%s: an admin badge has no rule to take parameters", b.ID)
		}
		if err := b.checkArt(); err != nil {
			return nil, fmt.Errorf("%s: %w", b.ID, err)
		}
		seen[b.ID] = true
	}
	return all, nil
}

var (
	artPattern  = regexp.MustCompile(`^tools/art/src/[a-z0-9-]+\.png$`)
	namePattern = idPattern
)

// checkArt refuses art that names a file outside tools/art/src or a use the composer lacks, and a
// picture or shield without a name and a size.
func (b Badge) checkArt() error {
	if b.Art != nil && (!artPattern.MatchString(b.Art.Src) || (b.Art.Use != ArtBadge && b.Art.Use != ArtMark)) {
		return fmt.Errorf("art %+v: want a source tools/art/src/<name>.png and a use of %q or %q", *b.Art, ArtBadge, ArtMark)
	}
	for _, p := range []*Picture{b.Picture, b.Shield} {
		if p != nil && (!namePattern.MatchString(p.Name) || p.Width < 1 || p.Height < 1) {
			return fmt.Errorf("picture %+v: want a name and a positive size", *p)
		}
	}
	return nil
}
