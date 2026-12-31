package preview

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/web"
)

// premiereCover is a cover of one colour as a PNG.
func premiereCover(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, 72, 96))
	draw.Draw(m, m.Rect, image.NewUniform(c), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestPremiereWordsOnTheBoard: whatever a maker is called and calls the work, the words stay on the lit panel
// of the board, and nothing else of the scene changes but the frame on the stage.
func TestPremiereWordsOnTheBoard(t *testing.T) {
	t.Parallel()
	cover := image.NewRGBA(image.Rect(0, 0, 72, 96))
	longest := struct{ name, want string }{"The Extraordinarily Slow Correspondence of Two Small Harbours", ""}
	for i, n := range append(names, longest) {
		p := Premiere{Entry: "moon-garden", Title: n.name, Called: "An interactive experience by", By: names[(i*5)%len(names)].name}
		m, err := p.draw(cover, 1)
		if err != nil {
			t.Fatal(err)
		}
		draw.Draw(m, coverFrame, baseOf(t, "premiere"), coverFrame.Min, draw.Src)
		if got := changed(t, m, "premiere"); got.Empty() || !got.In(boardPanel) {
			t.Errorf("%q by %q is drawn in %v, outside %v", p.Title, p.By, got, boardPanel)
		}
		if got := changed(t, m, "premiere"); got.Dy() < 24 {
			t.Errorf("%q by %q is drawn in %v, too small to read", p.Title, p.By, got)
		}
	}
}

// TestPremiereSaysTheMaker: the board says the kind and the maker in one line. A name that the site's letters
// cannot write leaves the kind alone there.
func TestPremiereSaysTheMaker(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ by, want string }{
		{"Ada and the Tide Pool Club", "A game by Ada and the Tide Pool Club"},
		{"Ёлка", "A game by Ёлка"},
		{"月の庭", "A game"},
		{"", "A game"},
	} {
		if got := (Premiere{Called: "A game by", By: c.by}).maker(); got != c.want {
			t.Errorf("by %q the board says %q, want %q", c.by, got, c.want)
		}
	}
	long := "Bartholomew Featherstonehaugh and the Night Ferry Collective" // 60 letters
	for _, k := range web.Kinds() {
		of, err := (Premiere{Called: k.Billed(), By: long}).makerLine()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(of.lines, " "); got != k.Billed()+" "+long {
			t.Errorf("%s: the board cuts the maker to %q", k.Word, got)
		}
	}
}

// TestPremiereDiffers: the picture changes with the title, the maker and the cover, so its address can too.
func TestPremiereDiffers(t *testing.T) {
	t.Parallel()
	green, red := premiereCover(t, color.RGBA{G: 200, A: 255}), premiereCover(t, color.RGBA{R: 200, A: 255})
	seen := map[string]string{}
	for what, p := range map[string]Premiere{
		"the first":     {Entry: "a", Title: "Moon", Called: "A game by", By: "Ada", Cover: green},
		"another title": {Entry: "a", Title: "Moss", Called: "A game by", By: "Ada", Cover: green},
		"another maker": {Entry: "a", Title: "Moon", Called: "A game by", By: "Bea", Cover: green},
		"another kind":  {Entry: "a", Title: "Moon", Called: "A book by", By: "Ada", Cover: green},
		"another cover": {Entry: "a", Title: "Moon", Called: "A game by", By: "Ada", Cover: red},
	} {
		body, err := p.PNG()
		open(t, what, body, err)
		if was, ok := seen[string(body)]; ok {
			t.Errorf("%s has the picture of %s", what, was)
		}
		seen[string(body)] = what
	}
}

// TestPremiereCover: the cover fills its frame on the stage, and nobody waits for a picture that is none.
func TestPremiereCover(t *testing.T) {
	t.Parallel()
	body, err := Premiere{Entry: "a", Title: "Moon", Called: "A game by", By: "Ada", Cover: premiereCover(t, color.RGBA{G: 200, A: 255})}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	m, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []image.Point{coverFrame.Min, coverFrame.Max.Sub(image.Pt(1, 1)), coverFrame.Min.Add(coverFrame.Size().Div(2))} {
		if r, g, b, _ := m.At(at.X, at.Y).RGBA(); r>>8 > 8 || g>>8 < 190 || b>>8 > 8 {
			t.Errorf("at %v the frame shows %d %d %d in place of the cover", at, r>>8, g>>8, b>>8)
		}
	}
	if out := coverFrame.Min.Sub(image.Pt(1, 1)); m.At(out.X, out.Y) != color.Color(color.RGBA{5, 5, 26, 255}) {
		t.Errorf("at %v the frame has no dark edge: %v", out, m.At(out.X, out.Y))
	}
	if _, err := (Premiere{Entry: "a", Cover: []byte("no picture")}).PNG(); err == nil {
		t.Error("a cover that is no picture is drawn")
	}
}

// TestPremiereWeight: a cover of noise beside the longest words stays under 290 KB.
func TestPremiereWeight(t *testing.T) {
	t.Parallel()
	body, err := Premiere{Entry: "noise", Title: strings.Repeat("WM ", 20), Called: "An interactive experience by", By: strings.Repeat("WM ", 20), Cover: noise(t)}.PNG()
	open(t, "a premiere of noise", body, err)
	if len(body) > most {
		t.Errorf("the picture weighs %d bytes, want %d at most", len(body), most)
	}
	t.Logf("a cover of noise makes %d bytes", len(body))
}
