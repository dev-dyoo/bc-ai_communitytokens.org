package badges

import (
	"slices"
	"strings"
	"testing"
)

func TestStickersManifest(t *testing.T) {
	all := Stickers()
	wantIDs := []string{"modality-text", "modality-images", "modality-audio", "modality-video"}
	if len(all) != len(wantIDs) {
		t.Fatalf("Stickers() has %d entries, want %d", len(all), len(wantIDs))
	}
	// The wording follows April's sheets. The ids, labels, descriptions and capabilities stay, so
	// every page and embedded image goes on meaning what it did.
	wantLines := [][]string{{"Chat", "Buddy"}, {"Pixel", "Creator"}, {"Sound", "Crafter"}, {"Film", "Maker"}}
	wantLabels := []string{"Text", "Images", "Audio", "Video"}
	for i, id := range wantIDs {
		s := all[i]
		if !slices.Equal(s.Lines, wantLines[i]) || s.Label != wantLabels[i] {
			t.Errorf("%s reads %q and is labelled %q, want %q and %q", id, s.Lines, s.Label, wantLines[i], wantLabels[i])
		}
		if s.ID != id {
			t.Errorf("sticker %d id = %q, want %q", i, s.ID, id)
		}
		got, ok := GetSticker(id)
		if !ok || got.ID != id || got.Label != s.Label {
			t.Errorf("GetSticker(%q) = %+v, %v", id, got, ok)
		}
	}
	for _, bad := range []string{"", "text", "modality-smell", "MODALITY-TEXT"} {
		if _, ok := GetSticker(bad); ok {
			t.Errorf("GetSticker(%q) unexpectedly matched", bad)
		}
	}
}

func TestStickersAreCopies(t *testing.T) {
	all := Stickers()
	all[0].Label = "mutated"
	all[0].Lines[0] = "mutated"
	all[0].Capabilities[0] = "mutated"
	got, _ := GetSticker("modality-text")
	if got.Label != "Text" || got.Lines[0] != "Chat" || got.Capabilities[0] != "chat" {
		t.Errorf("Stickers() mutation leaked: %+v", got)
	}
}

func TestStickersForCapabilities(t *testing.T) {
	cases := []struct {
		name string
		caps []string
		want []string
	}{
		{"empty defaults to text", nil, []string{"modality-text"}},
		{"unknown defaults to text", []string{"bogus"}, []string{"modality-text"}},
		{"chat only", []string{"chat"}, []string{"modality-text"}},
		{"images only", []string{"images"}, []string{"modality-images"}},
		{"speech only maps to audio", []string{"speech"}, []string{"modality-audio"}},
		{"transcriptions only maps to audio", []string{"transcriptions"}, []string{"modality-audio"}},
		{"speech and transcriptions deduplicate audio", []string{"speech", "transcriptions"}, []string{"modality-audio"}},
		{"video only", []string{"videos"}, []string{"modality-video"}},
		{"mixed unordered keeps canonical order", []string{"videos", "transcriptions", "images", "chat"}, []string{"modality-text", "modality-images", "modality-audio", "modality-video"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := StickersForCapabilities(tc.caps)
			ids := make([]string, len(got))
			for i, s := range got {
				ids[i] = s.ID
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("StickersForCapabilities(%v) = %v, want %v", tc.caps, ids, tc.want)
			}
		})
	}
}

func TestParseStickersRejects(t *testing.T) {
	good := `{"id":"modality-x","modality":"x","label":"X","lines":["LINE 1"],"alt":"X alt","description":"Does X.","capabilities":["chat"]}`
	if _, err := parseStickers([]byte("[" + good + "]")); err != nil {
		t.Fatalf("good sticker manifest rejected: %v", err)
	}
	for name, body := range map[string]string{
		"not a list":         `{}`,
		"empty":              `[]`,
		"unknown field":      strings.Replace("["+good+"]", `"chat"]}`, `"chat"],"extra":1}`, 1),
		"repeated id":        "[" + good + "," + good + "]",
		"repeated modality":  "[" + good + "," + strings.Replace(good, `"modality-x"`, `"modality-y"`, 1) + "]",
		"bad id":             strings.Replace("["+good+"]", `"modality-x"`, `"Modality X"`, 1),
		"empty lines":        strings.Replace("["+good+"]", `["LINE 1"]`, `[]`, 1),
		"empty description":  strings.Replace("["+good+"]", `"Does X."`, `""`, 1),
		"unknown capability": strings.Replace("["+good+"]", `"chat"`, `"smell"`, 1),
		"no capabilities":    strings.Replace("["+good+"]", `["chat"]`, `[]`, 1),
		"trailing data":      "[" + good + "] []",
	} {
		if _, err := parseStickers([]byte(body)); err == nil {
			t.Errorf("%s: parseStickers accepted %s", name, body)
		}
	}
}
