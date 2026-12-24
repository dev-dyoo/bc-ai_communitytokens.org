package main

import (
	"image"
	"slices"
	"strings"
	"testing"
)

// TestStickerLook: the four modality stickers are drawn on the lines of April's sheets: a frame with
// cut corners, clear outside it so the sticker sits on any page, a dithered ground, and the label
// in white at 4.5:1 or more on every tone of that ground. Each sticker has a ground of its own.
// Every composed badge keeps its four square corners, so the frame alone tells what a box can do
// now from what it was awarded.
func TestStickerLook(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	corners := []image.Point{{X: 0, Y: 0}, {X: badgeW - 1, Y: 0}, {X: 0, Y: badgeH - 1}, {X: badgeW - 1, Y: badgeH - 1}}
	grounds := map[ground]string{}
	for _, st := range in.stickers {
		if strings.Contains(strings.Join(st.Lines, " "), "98") {
			t.Errorf("%s still reads %q", st.ID, st.Lines)
		}
		m, err := in.drawSticker(st)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range corners {
			if c := m.NRGBAAt(p.X, p.Y); c.A != 0 {
				t.Errorf("%s: the corner %v is %v, want it cut away", st.ID, p, c)
			}
		}
		clear := 0
		for y := range badgeH {
			for x := range badgeW {
				if m.NRGBAAt(x, y).A == 0 {
					clear++
				}
			}
		}
		if clear > 80 {
			t.Errorf("%s: %d clear pixels, more than the four cut corners", st.ID, clear)
		}
		g := stickerDesigns[st.ID].ground
		if other := grounds[g]; other != "" {
			t.Errorf("%s has the ground of %s", st.ID, other)
		}
		grounds[g] = st.ID
		for _, tone := range []struct {
			name string
			r    float64
		}{{"light", contrast(stickerPalette['W'], g.light)}, {"dark", contrast(stickerPalette['W'], g.dark)}} {
			if tone.r < 4.5 {
				t.Errorf("%s: the label is %.2f:1 on the ground's %s tone", st.ID, tone.r, tone.name)
			}
		}
		if !slices.ContainsFunc(in.badges, func(b badge) bool { return !b.wholeArt() }) {
			t.Fatal("no composed badge to compare with")
		}
	}
	for _, b := range in.badges {
		if b.wholeArt() {
			continue
		}
		m, err := in.draw(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range corners {
			if m.NRGBAAt(p.X, p.Y).A != 255 {
				t.Errorf("%s: the corner %v is clear; cut corners are the stickers'", b.ID, p)
			}
		}
	}
}

// TestStickerFaults: a sticker with no design, too many lines or a line wider than the column is
// refused, with the sticker named.
func TestStickerFaults(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for want, st := range map[string]sticker{
		"no sticker design": {ID: "modality-smell", Lines: []string{"Nose"}},
		"one or two":        {ID: "modality-text", Lines: []string{"a", "b", "c"}},
		"px wide":           {ID: "modality-text", Lines: []string{"Contributor"}},
		"é":                 {ID: "modality-text", Lines: []string{"Café"}},
	} {
		if _, err := in.drawSticker(st); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), st.ID) {
			t.Errorf("%v: %v, want an error naming %q", st, err, want)
		}
	}
}
