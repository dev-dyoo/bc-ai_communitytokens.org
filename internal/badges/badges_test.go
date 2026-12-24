package badges

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/png"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// design is the set in docs/design/2026-12-11-badges-design.md, in its order, with the parameters
// the rules read: the nine first badges, and before the Foundation's the eleven of issue #407 and the three of #392.
var design = []struct {
	id, label, kind, howEarned string
	params                     map[string]int
}{
	{"compute-provider", "Compute Provider", KindRule, "The box answered its first call (a 2xx ledger row).", map[string]int{"calls": 1}},
	{"genesis-member", "Genesis Member", KindRule, "The box was enrolled by the end of 31 December 2026, Vancouver time.", map[string]int{"year": 2026, "month": 12, "day": 31}},
	{"gpu-contributor", "GPU Contributor", KindRule, "The box's card reports a GPU.", map[string]int{}},
	{"network-node", "Network Node", KindRule, "The box has been online for 24 hours in total.", map[string]int{"hours": 24}},
	{"public-ai-supporter", "Public AI Supporter", KindRule, "The box has answered 100 calls.", map[string]int{"calls": 100}},
	{"friend-bringer", "Friend Bringer", KindRule, "A box enrolled through this box's invite link answered its first call for another key.", map[string]int{"referrals": 1}},
	{"ai-worker", "AI Worker", KindRule, "The box has answered 1,000 calls made with keys other than its own.", map[string]int{"calls": 1000}},
	{"image-generator", "Image Generator", KindRule, "The box made a picture for a call made with a key other than its own.", map[string]int{}},
	{"video-generator", "Video Generator", KindRule, "The box made a video for a call made with a key other than its own.", map[string]int{}},
	{"voice-generator", "Voice Generator", KindRule, "The box read text aloud for a call made with a key other than its own.", map[string]int{}},
	{"transcribe-bot", "Transcribe Bot", KindRule, "The box turned a recording into text for a call made with a key other than its own.", map[string]int{}},
	{"cuda-runner", "CUDA Runner", KindRule, "The box has an NVIDIA graphics card and has answered a call made with a key other than its own.", map[string]int{}},
	{"multi-gpu-operator", "Multi-GPU Operator", KindRule, "The box has two or more graphics processors and has answered a call made with a key other than its own.", map[string]int{"gpus": 2}},
	{"memory-contributor", "Memory Contributor", KindRule, "The box is a computer with 64 GB of memory or more and has answered a call made with a key other than its own.", map[string]int{"memory_gb": 64, "linux_memory_gb": 62}},
	{"seed-recruiter", "Seed Recruiter", KindRule, "Three computers that joined through this box's invite link have each answered a call made with a key other than their own.", map[string]int{"referrals": 3}},
	{"network-weaver", "Network Weaver", KindRule, "Ten computers that joined through this box's invite link have each answered a call made with a key other than their own.", map[string]int{"referrals": 10}},
	{"growth-ambassador", "Growth Ambassador", KindRule, "Fifteen computers that joined through this box's invite link have each answered a call made with a key other than their own.", map[string]int{"referrals": 15}},
	{"speed-tuner", "Speed Tuner", KindRule, "Of the box's last 100 answered chats with a token count, at least 90 took 10 seconds or less for a standard answer of 300 tokens. The chats came from at least three keys other than its own.", map[string]int{"calls": 100, "quick": 90, "keys": 3, "seconds": 10}},
	{"clean-streak", "Clean Streak", KindRule, "The box answered 100 calls in a row with no failure of its own between them. The calls came from at least three keys other than its own.", map[string]int{"calls": 100, "keys": 3}},
	{"uptime-hero", "Uptime Hero", KindRule, "The box was connected for at least 95% of the time over 7 days in a row.", map[string]int{"days": 7, "percent": 95}},
	{"eow-founder", "EoW Founder", KindAdmin, "Granted by the Foundation.", map[string]int{}},
	{"eow-member", "EoW Member", KindAdmin, "Granted by the Foundation.", map[string]int{}},
	{"community-builder", "Community Builder", KindAdmin, "Granted by the Foundation.", map[string]int{}},
}

// themes are the badge frames' colours from the mock-ups; each is a --<theme> colour in
// web/style.css.
var themes = []string{"cobalt", "purple", "teal", "gold", "black"}

// TestManifest: the manifest holds the design's badges in its order, with their labels,
// kinds, how-earned sentences and rule parameters; each draws an icon from the icon library, takes
// a theme from the mock-ups, and sets its label in one or two lines.
func TestManifest(t *testing.T) {
	all := All()
	if len(all) != len(design) {
		t.Fatalf("All() has %d badges, want %d", len(all), len(design))
	}
	icons := iconIDs(t)
	for i, w := range design {
		b := all[i]
		if b.ID != w.id || b.Label != w.label || b.Kind != w.kind || b.HowEarned != w.howEarned {
			t.Errorf("badge %d: %q %q %q %q, want %q %q %q %q", i, b.ID, b.Label, b.Kind, b.HowEarned, w.id, w.label, w.kind, w.howEarned)
		}
		if !maps.Equal(b.Params, w.params) {
			t.Errorf("%s: params %v, want %v", w.id, b.Params, w.params)
		}
		if !icons[b.Icon] {
			t.Errorf("%s: icon %q is not in web/img/icons/icons.json", w.id, b.Icon)
		}
		if !slices.Contains(themes, b.Theme) {
			t.Errorf("%s: theme %q, want one of %v", w.id, b.Theme, themes)
		}
		if n := len(b.Lines); n < 1 || n > 2 || strings.Join(b.Lines, " ") != b.Label || slices.Contains(b.Lines, "") {
			t.Errorf("%s: lines %q do not set the label %q in one or two lines", w.id, b.Lines, b.Label)
		}
		got, ok := Get(w.id)
		if !ok || got.ID != w.id || got.Label != w.label {
			t.Errorf("Get(%q) = %q, %v", w.id, got.ID, ok)
		}
	}
	for _, id := range []string{"", "nope", "Compute-Provider", "compute-provider "} {
		if _, ok := Get(id); ok {
			t.Errorf("Get(%q) found a badge", id)
		}
	}
}

// TestShowOrder: every badge of the manifest has a place of its own, from 1, in the order the pages
// keep when a box holds more than they have room for: the Foundation's badges, then Genesis Member,
// then the hardest to come by. A badge that another on the same count goes beyond, such as the
// 100th call beside the 1,000th, comes after it. An id the manifest lacks has no place.
func TestShowOrder(t *testing.T) {
	at := map[int]string{}
	for _, b := range All() {
		n := ShowOrder(b.ID)
		if n < 1 || n > len(All()) || at[n] != "" {
			t.Errorf("%s has place %d, beside %q", b.ID, n, at[n])
		}
		at[n] = b.ID
	}
	for _, chain := range [][]string{
		{"eow-founder", "eow-member", "community-builder", "genesis-member", "ai-worker"},
		{"ai-worker", "public-ai-supporter", "compute-provider"},
		{"growth-ambassador", "network-weaver", "seed-recruiter", "friend-bringer"},
		{"multi-gpu-operator", "cuda-runner", "gpu-contributor"},
		{"clean-streak", "public-ai-supporter"},
		{"uptime-hero", "network-node"},
	} {
		for i := range len(chain) - 1 {
			if ShowOrder(chain[i]) >= ShowOrder(chain[i+1]) {
				t.Errorf("%s (%d) does not come before %s (%d)", chain[i], ShowOrder(chain[i]), chain[i+1], ShowOrder(chain[i+1]))
			}
		}
	}
	if n := ShowOrder("nope"); n != 0 {
		t.Errorf("an unknown badge has place %d", n)
	}
}

// TestAllIsACopy: a caller that changes what All or Get returned leaves the manifest as it was.
func TestAllIsACopy(t *testing.T) {
	a := All()
	a[0].Label = "changed"
	a[0].Lines[0] = "changed"
	a[1].Params["year"] = 1999
	b, _ := Get("network-node")
	b.Params["hours"] = 1
	b.Lines[0] = "changed"
	c := All()
	if c[0].Label != "Compute Provider" || c[0].Lines[0] != "Compute" || c[1].Params["year"] != 2026 {
		t.Errorf("All() after a caller's change: %q %q %v", c[0].Label, c[0].Lines, c[1].Params)
	}
	if d, _ := Get("network-node"); d.Params["hours"] != 24 || d.Lines[0] != "Network" {
		t.Errorf("Get after a caller's change: %v %q", d.Params, d.Lines)
	}
}

// TestParseRejects: a manifest the gateway cannot trust fails to load: unknown fields, repeated or
// malformed ids, a kind outside rule and admin, lines that do not set the label, a missing icon,
// theme or sentence, and an empty list.
func TestParseRejects(t *testing.T) {
	good := `{"id":"a-b","label":"A B","lines":["A","B"],"icon":"globe","theme":"teal","kind":"rule","how_earned":"The box did it.","params":{"calls":1}}`
	if _, err := parse([]byte("[" + good + "]")); err != nil {
		t.Fatalf("a good manifest: %v", err)
	}
	for name, body := range map[string]string{
		"not a list":        `{}`,
		"empty":             `[]`,
		"unknown field":     `[{"id":"a-b","label":"A B","lines":["A","B"],"icon":"globe","theme":"teal","kind":"rule","how_earned":"x.","extra":1}]`,
		"repeated id":       "[" + good + "," + good + "]",
		"malformed id":      strings.Replace("["+good+"]", `"a-b"`, `"A B"`, 1),
		"kind":              strings.Replace("["+good+"]", `"rule"`, `"auto"`, 1),
		"lines":             strings.Replace("["+good+"]", `["A","B"]`, `["A","C"]`, 1),
		"three lines":       strings.Replace(strings.Replace("["+good+"]", `["A","B"]`, `["A","B","C"]`, 1), `"A B"`, `"A B C"`, 1),
		"empty line":        strings.Replace(strings.Replace("["+good+"]", `["A","B"]`, `["A",""]`, 1), `"A B"`, `"A "`, 1),
		"no icon":           strings.Replace("["+good+"]", `"globe"`, `""`, 1),
		"no theme":          strings.Replace("["+good+"]", `"teal"`, `""`, 1),
		"no sentence":       strings.Replace("["+good+"]", `"The box did it."`, `""`, 1),
		"trailing data":     "[" + good + "] []",
		"admin with params": strings.Replace("["+good+"]", `"rule"`, `"admin"`, 1),
	} {
		if _, err := parse([]byte(body)); err == nil {
			t.Errorf("%s: parse accepted %s", name, body)
		}
	}
}

// TestSuppliedArt: the two Foundation badges that carry supplied art name it. EoW Member is the
// Member banner scaled to 88×31; EoW Founder is the same banner recoloured gold and black
// (tools/art/eow_founder.py), scaled the same way. Each badge's picture and EoW Founder's shield are files in web/img/badges/art at
// the size the manifest gives, in PNG and WebP at 1x and 2x; the art sources exist.
func TestSuppliedArt(t *testing.T) {
	want := map[string]struct {
		art     Art
		picture Picture
		shield  *Picture
	}{
		"eow-member":  {Art{"tools/art/src/eow-member.png", ArtBadge}, Picture{"eow-member", 264, 126}, nil},
		"eow-founder": {Art{"tools/art/src/eow-founder-banner.png", ArtBadge}, Picture{"eow-founder", 180, 157}, &Picture{"eow-founder-40", 46, 40}},
	}
	art := os.DirFS("../../web/img/badges/art")
	for _, b := range All() {
		w, ok := want[b.ID]
		if !ok {
			if b.Art != nil || b.Picture != nil || b.Shield != nil {
				t.Errorf("%s carries supplied art", b.ID)
			}
			continue
		}
		if b.Art == nil || *b.Art != w.art {
			t.Errorf("%s: art %v, want %v", b.ID, b.Art, w.art)
		}
		if b.Picture == nil || *b.Picture != w.picture {
			t.Errorf("%s: picture %v, want %v", b.ID, b.Picture, w.picture)
		}
		if (b.Shield == nil) != (w.shield == nil) || (w.shield != nil && *b.Shield != *w.shield) {
			t.Errorf("%s: shield %v, want %v", b.ID, b.Shield, w.shield)
		}
		if _, err := os.Stat("../../" + w.art.Src); err != nil {
			t.Errorf("%s: %v", b.ID, err)
		}
		for _, p := range []*Picture{b.Picture, b.Shield} {
			if p == nil {
				continue
			}
			for _, f := range []struct {
				suffix, ext string
				k           int
			}{{"", "png", 1}, {"@2x", "png", 2}, {"", "webp", 1}, {"@2x", "webp", 2}} {
				name := p.Name + f.suffix + "." + f.ext
				body, err := fs.ReadFile(art, name)
				if err != nil {
					t.Errorf("%s: %v", b.ID, err)
					continue
				}
				cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
				if f.ext == "png" && (err != nil || cfg.Width != f.k*p.Width || cfg.Height != f.k*p.Height) {
					t.Errorf("%s is %dx%d (%v), want %dx%d", name, cfg.Width, cfg.Height, err, f.k*p.Width, f.k*p.Height)
				}
				if f.ext == "webp" {
					if len(body) == 0 {
						t.Errorf("%s is empty", name)
					}
				}
				if len(body) > 300_000 {
					t.Errorf("%s is %d bytes, over 300 KB", name, len(body))
				}
			}
		}
	}
	if got := ArtAlt("eow-emblem"); got != "EoW" {
		t.Errorf("ArtAlt(eow-emblem) = %q", got)
	}
}

// TestParseArt: art takes a source under tools/art/src and a use of badge or mark; a picture or a
// shield takes a name and a positive size.
func TestParseArt(t *testing.T) {
	base := `{"id":"a-b","label":"A B","lines":["A","B"],"icon":"globe","theme":"teal","kind":"admin","how_earned":"x.",%s}`
	for body, ok := range map[string]bool{
		`"art":{"src":"tools/art/src/a.png","use":"badge"}`:                                            true,
		`"art":{"src":"tools/art/src/a.png","use":"mark"},"picture":{"name":"a","width":9,"height":9}`: true,
		`"art":{"src":"tools/art/src/a.png","use":"frame"}`:                                            false,
		`"art":{"src":"../a.png","use":"badge"}`:                                                       false,
		`"art":{"src":"","use":"badge"}`:                                                               false,
		`"picture":{"name":"a","width":0,"height":9}`:                                                  false,
		`"picture":{"name":"A b","width":9,"height":9}`:                                                false,
		`"shield":{"name":"a","width":9,"height":-1}`:                                                  false,
	} {
		_, err := parse([]byte("[" + strings.Replace(base, "%s", body, 1) + "]"))
		if (err == nil) != ok {
			t.Errorf("%s: parse error %v, want ok=%v", body, err, ok)
		}
	}
}

// iconIDs are the ids in the icon library's manifest.
func iconIDs(t *testing.T) map[string]bool {
	t.Helper()
	body, err := os.ReadFile("../../web/img/icons/icons.json")
	if err != nil {
		t.Fatal(err)
	}
	var icons []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &icons); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, ic := range icons {
		ids[ic.ID] = true
	}
	return ids
}
