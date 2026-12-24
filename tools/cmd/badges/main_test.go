package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repo is the repository root as the tests see it, from tools/cmd/badges.
var repo = os.DirFS("../../..")

// sizes are the scales the composer writes and the size of each.
var sizes = map[string]image.Point{"": {88, 31}, "@2x": {176, 62}, "@4x": {352, 124}}

// TestComposeDeterministic: composing twice gives the same bytes, and they are the committed
// files in web/img/badges, three per badge and no others; each is its size, the 2x and 4x are the
// 1x scaled by nearest neighbour, and every pixel is opaque in a colour web/style.css names.
func TestComposeDeterministic(t *testing.T) {
	first, err := compose(repo)
	if err != nil {
		t.Fatal(err)
	}
	second, err := compose(repo)
	if err != nil {
		t.Fatal(err)
	}
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.badges) != 23 || len(in.stickers) != 4 || len(first) != 3*(len(in.badges)+len(in.stickers)) {
		t.Fatalf("composed %d files for %d badges and %d stickers", len(first), len(in.badges), len(in.stickers))
	}
	committed := map[string]bool{}
	entries, err := fs.ReadDir(repo, outDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue // art/ holds the pictures the pages show, which the composer does not write
		}
		committed[path.Join(outDir, e.Name())] = true
		if _, ok := first[path.Join(outDir, e.Name())]; !ok {
			t.Errorf("%s/%s is not a badge the manifest lists", outDir, e.Name())
		}
	}
	palette := paletteSet(in.palette)
	for _, b := range in.badges {
		var one *image.NRGBA
		for _, suffix := range []string{"", "@2x", "@4x"} {
			name := path.Join(outDir, b.ID+suffix+".png")
			got, ok := first[name]
			if !ok {
				t.Errorf("%s was not composed", name)
				continue
			}
			if !bytes.Equal(got, second[name]) {
				t.Errorf("%s: two runs gave different bytes", name)
			}
			disk, err := fs.ReadFile(repo, name)
			switch {
			case err != nil:
				t.Errorf("%s is not committed: %v", name, err)
			case !bytes.Equal(got, disk):
				t.Errorf("%s: the committed file differs from what the composer makes; run go run ./cmd/badges in tools/", name)
			}
			m := decode(t, name, got)
			if m.Rect.Size() != sizes[suffix] {
				t.Errorf("%s is %v, want %v", name, m.Rect.Size(), sizes[suffix])
				continue
			}
			// Supplied art is drawn in its own colours: a whole-badge image anywhere, a mark inside
			// the square the composer sets it in.
			var art image.Rectangle
			if b.Art != nil && b.Art.Use == artMark {
				l, err := in.layout(b)
				if err != nil {
					t.Fatal(err)
				}
				art = scaleRect(l.icon, sizes[suffix].X/badgeW)
			}
			for y := range m.Rect.Dy() {
				for x := range m.Rect.Dx() {
					c := m.NRGBAAt(x, y)
					if b.Art != nil && b.Art.Use == artBadge || image.Pt(x, y).In(art) {
						continue
					}
					if c.A != 255 || !palette[c] {
						t.Fatalf("%s: pixel (%d,%d) is %v, which is not opaque in a colour style.css names", name, x, y, c)
					}
				}
			}
			switch {
			case suffix == "":
				one = m
			case b.Art != nil && b.Art.Use == artBadge:
				// Whole-badge art is scaled from its source at each size, not from the 1x.
				if one != nil && nearest(one, m) {
					t.Errorf("%s is the 1x scaled by nearest neighbour, not scaled from the source", name)
				}
			case one != nil && !nearest(one, m):
				t.Errorf("%s is not %s scaled by nearest neighbour", name, b.ID+".png")
			}
		}
	}
	for _, st := range in.stickers {
		var one *image.NRGBA
		for _, suffix := range []string{"", "@2x", "@4x"} {
			name := path.Join(outDir, st.ID+suffix+".png")
			got, ok := first[name]
			if !ok {
				t.Errorf("%s was not composed", name)
				continue
			}
			if !bytes.Equal(got, second[name]) {
				t.Errorf("%s: two runs gave different bytes", name)
			}
			disk, err := fs.ReadFile(repo, name)
			switch {
			case err != nil:
				t.Errorf("%s is not committed: %v", name, err)
			case !bytes.Equal(got, disk):
				t.Errorf("%s: the committed file differs from what the composer makes; run go run ./cmd/badges in tools/", name)
			}
			m := decode(t, name, got)
			if m.Rect.Size() != sizes[suffix] {
				t.Errorf("%s is %v, want %v", name, m.Rect.Size(), sizes[suffix])
				continue
			}
			for y := range m.Rect.Dy() {
				for x := range m.Rect.Dx() {
					if c := m.NRGBAAt(x, y); c.A != 255 && c.A != 0 {
						t.Fatalf("%s: pixel (%d,%d) is part clear (%v)", name, x, y, c)
					}
				}
			}
			if suffix == "" {
				one = m
			} else if one != nil && !nearest(one, m) {
				t.Errorf("%s is not %s scaled by nearest neighbour", name, st.ID+".png")
			}
		}
	}
	for name := range first {
		if !committed[name] {
			t.Errorf("%s is composed but not committed", name)
		}
	}
}

// TestLabelCrisp: each label is set from the font's own pixels, so its mask holds no partial
// alpha, and on the 1x badge every pixel of the label's box is the theme's face or the text colour.
func TestLabelCrisp(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range in.badges {
		if b.wholeArt() {
			continue
		}
		l, err := in.layout(b)
		if err != nil {
			t.Fatalf("%s: %v", b.ID, err)
		}
		m, err := in.draw(b)
		if err != nil {
			t.Fatalf("%s: %v", b.ID, err)
		}
		fill, text := in.palette[themes[b.Theme].face], in.palette[textColour]
		ink := 0
		for _, line := range l.lines {
			mask := line.mask
			for y := mask.Rect.Min.Y; y < mask.Rect.Max.Y; y++ {
				for x := mask.Rect.Min.X; x < mask.Rect.Max.X; x++ {
					a := mask.AlphaAt(x, y).A
					if a != 0 && a != 255 {
						t.Fatalf("%s: label mask has alpha %d at (%d,%d)", b.ID, a, x, y)
					}
					c := m.NRGBAAt(x, y)
					switch {
					case a == 255 && c != text:
						t.Errorf("%s: label pixel (%d,%d) is %v, want the text colour", b.ID, x, y, c)
					case a == 0 && c != fill:
						t.Errorf("%s: pixel (%d,%d) between the letters is %v, want the fill", b.ID, x, y, c)
					case a == 255:
						ink++
					}
				}
			}
			if !mask.Rect.In(l.inner) {
				t.Errorf("%s: line %q at %v leaves the face %v", b.ID, line.text, mask.Rect, l.inner)
			}
			if b.Art != nil && line.mask.Rect.Overlaps(l.icon) {
				t.Errorf("%s: line %q at %v runs into the mark at %v", b.ID, line.text, line.mask.Rect, l.icon)
			}
			if line.mask.Rect.Overlaps(l.icon) && b.Art == nil && !iconClear(in.masters[b.Icon], l.icon, line.mask.Rect) {
				t.Errorf("%s: line %q at %v runs into the icon's pixels at %v", b.ID, line.text, line.mask.Rect, l.icon)
			}
		}
		if ink == 0 {
			t.Errorf("%s: the label drew nothing", b.ID)
		}
	}
}

// TestLabelsFit: a label line wider than the room beside and below the icon is refused, with the
// line and its width named, rather than drawn over the frame.
func TestLabelsFit(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	b := in.badges[0]
	b.Lines = []string{"Contributor Contributor"}
	_, err = in.draw(b)
	if err == nil || !strings.Contains(err.Error(), `"Contributor Contributor"`) || !strings.Contains(err.Error(), "px") {
		t.Errorf("an overlong line: %v", err)
	}
	// A second line too wide for the column, and for the face below the icon too.
	b.Lines = []string{"GPU", "Contributor Contributor"}
	if _, err := in.draw(b); err == nil || !strings.Contains(err.Error(), "neither") {
		t.Errorf("a second line too wide for the face: %v", err)
	}
	// A second line that would fit across the face, under an icon too tall to leave it room.
	b.Icon = "globe"
	b.Lines = []string{"GPU", "Contributor"}
	if _, err := in.draw(b); err == nil || !strings.Contains(err.Error(), "neither") {
		t.Errorf("a second line under a full-height icon: %v", err)
	}
	b.Lines = []string{"Contributor", "GPU"}
	if _, err := in.draw(b); err == nil || !strings.Contains(err.Error(), `"Contributor"`) {
		t.Errorf("a first line too wide for the column: %v", err)
	}
	b.Lines = []string{"Compute", "Provider", "Again"}
	if _, err := in.draw(b); err == nil {
		t.Error("three lines were drawn")
	}
	b.Lines = []string{"Café"}
	if _, err := in.draw(b); err == nil || !strings.Contains(err.Error(), "é") {
		t.Errorf("a letter the reader does not take: %v", err)
	}
}

// TestFontGrid: the label font draws each glyph the labels use as squares on one pixel grid, so
// sampling the outline at the centre of each square gives the glyph's own pixels. Every outline
// point lies within gridSlack units of a grid line, far from the sample points half a pixel away.
// The font draws R's leg and the hyphen off that grid, so the test holds those two to the pixels a
// reviewer looked at.
func TestFontGrid(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	labels := []string{}
	for _, b := range in.badges {
		labels = append(labels, b.Lines...)
	}
	for _, st := range in.stickers {
		labels = append(labels, st.Lines...)
	}
	for _, label := range labels {
		for _, r := range label {
			if r == ' ' {
				continue
			}
			g, err := in.font.glyph(r)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range g.contours {
				for i, p := range c {
					dx := math.Abs(math.Remainder(float64(p.x-g.xMin), gridPitch))
					dy := math.Abs(math.Remainder(float64(p.y)-gridBaseline, gridPitch))
					if (dx > gridSlack || dy > gridSlack) && r != 'R' && r != '-' {
						t.Errorf("%q: point (%d,%d) is %.0f, %.0f units off the grid", r, p.x, p.y, dx, dy)
					}
					// Every edge runs along a grid line, so none cuts across a square.
					if q := c[(i+1)%len(c)]; p.x != q.x && p.y != q.y {
						t.Errorf("%q: the edge (%d,%d) to (%d,%d) is slanted", r, p.x, p.y, q.x, q.y)
					}
				}
			}
		}
	}
	for r, want := range map[rune][]string{
		'I': {"###", ".#.", ".#.", ".#.", ".#.", ".#.", "###"},
		'o': {".###.", "#...#", "#...#", "#...#", ".###."},
		'p': {".###.", "#...#", "#...#", "#...#", "####.", "#....", "#...."},
		'i': {"#", ".", "#", "#", "#", "#", "#"},
		'R': {".###.", "#...#", "#...#", "#...#", "####.", "#.##.", "#..##"},
		'-': {"###"},
	} {
		bm, err := in.font.bitmap(r)
		if err != nil {
			t.Fatal(err)
		}
		if got := bm.rows(); !slices.Equal(got, want) {
			t.Errorf("%q:\n%s\nwant\n%s", r, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestSquareB: the font's B has cut corners and a gap in its middle bar, so Transcribe Bot read as
// "Transcribe Got". That label sets a B with square left corners and a whole bar. Every other label
// keeps the font's B, and with it the images people already embed.
func TestSquareB(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	font, err := in.font.bitmap('B')
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, b := range in.badges {
		if b.wholeArt() {
			continue
		}
		l, err := in.layout(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range l.lines {
			if !strings.HasPrefix(line.text, "B") {
				continue
			}
			seen++
			want := strings.Join(font.rows(), " ")
			if b.ID == "transcribe-bot" {
				want = "####. #...# #...# ####. #...# #...# ####."
			}
			var rows []string
			r := line.mask.Rect
			for y := r.Max.Y - font.h; y < r.Max.Y; y++ {
				row := ""
				for x := r.Min.X; x < r.Min.X+font.w; x++ {
					if line.mask.AlphaAt(x, y).A != 0 {
						row += "#"
					} else {
						row += "."
					}
				}
				rows = append(rows, row)
			}
			if b.ID != "friend-bringer" && strings.Join(rows, " ") != want { // Bringer's g hangs below the line
				t.Errorf("%s's B is %q, want %q", b.ID, rows, want)
			}
		}
	}
	if seen < 3 {
		t.Errorf("%d labels start with B, want Community Builder, Friend Bringer and Transcribe Bot", seen)
	}
}

// TestThemes: each badge's theme is one the composer draws, in colours style.css names; the label
// reads on its face at 4.5:1 (WCAG 2.2 AA), a frame drawn in the theme's colour reaches 3:1
// against the face, and a tenth of the icon's pixels reach 3:1 against the face, the rule
// web/icons_test.go holds the masters to.
func TestThemes(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for name, th := range themes {
		for _, c := range []string{th.face, th.inner[0], th.inner[1]} {
			if _, ok := in.palette[c]; !ok {
				t.Errorf("theme %s: style.css :root names no --%s", name, c)
			}
		}
		for _, c := range th.inner {
			if c != bevel[0] && c != bevel[1] {
				if r := contrast(in.palette[c], in.palette[th.face]); r < 3 {
					t.Errorf("theme %s: the frame's --%s on the face is %.2f:1", name, c, r)
				}
			}
		}
	}
	text := in.palette[textColour]
	for _, b := range in.badges {
		th, ok := themes[b.Theme]
		if !ok {
			t.Errorf("%s: theme %q is not one the composer draws", b.ID, b.Theme)
			continue
		}
		fill := in.palette[th.face]
		if r := contrast(text, fill); r < 4.5 {
			t.Errorf("%s: the label on %s is %.2f:1", b.ID, b.Theme, r)
		}
		if b.wholeArt() {
			continue
		}
		m := in.masters[b.Icon]
		opaque, shows := 0, 0
		for y := range m.Rect.Dy() {
			for x := range m.Rect.Dx() {
				if c := m.NRGBAAt(x, y); c.A == 255 {
					opaque++
					if contrast(c, fill) >= 3 {
						shows++
					}
				}
			}
		}
		if opaque == 0 || float64(shows) < 0.1*float64(opaque) {
			t.Errorf("%s: %d of the icon's %d pixels reach 3:1 on %s", b.ID, shows, opaque, b.Theme)
		}
	}
}

// sheet is Ryan's badge sheet, and April's for the later badges, as the composer follows it: each badge's face colour, and the colour
// of the frame's inner ring where the sheet draws the frame in the theme's colour. EoW Founder is a
// black face inside a gold frame; the other six keep the grey bevel, light over shade.
var sheet = map[string]struct{ face, ring string }{
	"compute-provider":    {face: "teal"},
	"genesis-member":      {face: "black"},
	"gpu-contributor":     {face: "teal"},
	"network-node":        {face: "purple"},
	"public-ai-supporter": {face: "cobalt"},
	"friend-bringer":      {face: "purple"},
	"eow-founder":         {face: "black", ring: "gold"},
	"eow-member":          {face: "cobalt"},
	"community-builder":   {face: "purple"},
	// The badges of issue #407 take the nearest face to the ground April's sheets give each.
	"ai-worker":          {face: "cobalt"},
	"image-generator":    {face: "teal"},
	"video-generator":    {face: "purple"},
	"voice-generator":    {face: "purple"},
	"transcribe-bot":     {face: "cobalt"},
	"cuda-runner":        {face: "purple"},
	"multi-gpu-operator": {face: "cobalt"},
	"memory-contributor": {face: "purple"},
	"seed-recruiter":     {face: "teal"},
	"network-weaver":     {face: "purple"},
	"growth-ambassador":  {face: "cobalt"},
	// The performance badges of issue #392.
	"speed-tuner":  {face: "teal"},
	"clean-streak": {face: "cobalt"},
	"uptime-hero":  {face: "purple"},
}

// The sheet's gold: the gold pixels of EoW Founder's frame average (217,172,36), hue 45 degrees
// and lightness 50 per cent. --gold keeps within goldHueSlack degrees and goldLightSlack of it, so
// the badge reads gold beside the sheet; a gold darkened for a white label turns brown.
const (
	sheetGoldHue, sheetGoldLight = 45.0, 0.50
	goldHueSlack, goldLightSlack = 10.0, 0.10
)

// TestSheet: every badge draws its face and frame in the colours Ryan's sheet gives it, and
// --gold is the sheet's gold.
func TestSheet(t *testing.T) {
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range in.badges {
		want, ok := sheet[b.ID]
		if !ok {
			t.Errorf("%s is not on the sheet", b.ID)
			continue
		}
		if b.wholeArt() {
			continue // the supplied banner draws its own frame
		}
		m, err := in.draw(b)
		if err != nil {
			t.Fatalf("%s: %v", b.ID, err)
		}
		if got := mostCommon(m, face); got != in.palette[want.face] {
			t.Errorf("%s: the face is %v, want --%s %v", b.ID, got, want.face, in.palette[want.face])
		}
		top, bottom := "light", "shade"
		if want.ring != "" {
			top, bottom = want.ring, want.ring
		}
		if fault := ringFault(m, in.palette, top, bottom); fault != "" {
			t.Errorf("%s: %s", b.ID, fault)
		}
	}
	h, l := hueLight(in.palette["gold"])
	if math.Abs(h-sheetGoldHue) > goldHueSlack || math.Abs(l-sheetGoldLight) > goldLightSlack {
		t.Errorf("--gold is hue %.0f, lightness %.0f%%; the sheet's gold is hue %.0f, lightness %.0f%%",
			h, 100*l, sheetGoldHue, 100*sheetGoldLight)
	}
}

// ringFault names the first pixel of the frame's inner ring that is not top's colour along the top
// and left or bottom's along the bottom and right; it is empty when the ring is drawn so.
func ringFault(m *image.NRGBA, palette map[string]color.NRGBA, top, bottom string) string {
	ring := m.Rect.Inset(1)
	for y := ring.Min.Y; y < ring.Max.Y; y++ {
		for x := ring.Min.X; x < ring.Max.X; x++ {
			if image.Pt(x, y).In(ring.Inset(1)) {
				continue
			}
			name := top
			if x == ring.Max.X-1 || y == ring.Max.Y-1 {
				name = bottom
			}
			if c := m.NRGBAAt(x, y); c != palette[name] {
				return fmt.Sprintf("the frame's inner ring at (%d,%d) is %v, want --%s", x, y, c, name)
			}
		}
	}
	return ""
}

// mostCommon is the colour that covers most of r in m.
func mostCommon(m *image.NRGBA, r image.Rectangle) color.NRGBA {
	count := map[color.NRGBA]int{}
	var best color.NRGBA
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := m.NRGBAAt(x, y)
			count[c]++
			if count[c] > count[best] {
				best = c
			}
		}
	}
	return best
}

// hueLight is a colour's hue in degrees and its HSL lightness from 0 to 1.
func hueLight(c color.NRGBA) (hue, light float64) {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := max(r, g, b), min(r, g, b)
	light = (hi + lo) / 2
	d := hi - lo
	switch {
	case d == 0:
		return 0, light
	case hi == r:
		hue = math.Mod((g-b)/d, 6)
	case hi == g:
		hue = (b-r)/d + 2
	default:
		hue = (r-g)/d + 4
	}
	return math.Mod(60*hue+360, 360), light
}

// TestRun: the command writes the 81 files (23 badges and 4 modality stickers) under the root it is
// given, and fails with a message when the root lacks the manifest.
func TestRun(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{manifestPath, stickersManifestPath, iconsPath, fontPath, stylePath} {
		copyFile(t, name, dir)
	}
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range in.badges {
		copyFile(t, in.masterPaths[b.Icon], dir)
		if b.Art != nil {
			copyFile(t, b.Art.Src, dir)
		}
	}
	var out, errs bytes.Buffer
	if code := run([]string{"-root", dir}, &out, &errs); code != 0 {
		t.Fatalf("run: exit %d: %s", code, errs.String())
	}
	want, err := compose(repo)
	if err != nil {
		t.Fatal(err)
	}
	written := os.DirFS(dir)
	for name, body := range want {
		got, err := fs.ReadFile(written, name)
		if err != nil || !bytes.Equal(got, body) {
			t.Errorf("%s: written %d bytes (%v), want the %d composed", name, len(got), err, len(body))
		}
	}
	if !strings.Contains(out.String(), "81 files") {
		t.Errorf("run said %q", out.String())
	}
	errs.Reset()
	if code := run([]string{"-root", t.TempDir()}, &out, &errs); code == 0 || !strings.Contains(errs.String(), "badges.json") {
		t.Errorf("an empty root: exit %d, %q", code, errs.String())
	}
	if code := run([]string{"-nope"}, &out, &errs); code != 2 {
		t.Errorf("an unknown flag: exit %d", code)
	}
}

func decode(t *testing.T, name string, body []byte) *image.NRGBA {
	t.Helper()
	m, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	out := image.NewNRGBA(m.Bounds())
	for y := m.Bounds().Min.Y; y < m.Bounds().Max.Y; y++ {
		for x := m.Bounds().Min.X; x < m.Bounds().Max.X; x++ {
			out.Set(x, y, m.At(x, y))
		}
	}
	return out
}

// nearest reports whether big is small scaled up by a whole factor, each pixel a square block.
func nearest(small, big *image.NRGBA) bool {
	k := big.Rect.Dx() / small.Rect.Dx()
	if k < 2 || big.Rect.Dx() != k*small.Rect.Dx() || big.Rect.Dy() != k*small.Rect.Dy() {
		return false
	}
	for y := range big.Rect.Dy() {
		for x := range big.Rect.Dx() {
			if big.NRGBAAt(x, y) != small.NRGBAAt(x/k, y/k) {
				return false
			}
		}
	}
	return true
}

func paletteSet(p map[string]color.NRGBA) map[color.NRGBA]bool {
	s := map[color.NRGBA]bool{}
	for _, c := range p {
		s[c] = true
	}
	return s
}

// contrast is the WCAG 2.2 contrast ratio of two opaque colours.
func contrast(a, b color.NRGBA) float64 {
	lum := func(c color.NRGBA) float64 {
		ch := func(v uint8) float64 {
			s := float64(v) / 255
			if s <= 0.04045 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
	}
	la, lb := lum(a), lum(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// iconClear reports whether the master drawn at at has no opaque pixel inside r.
func iconClear(m *image.NRGBA, at, r image.Rectangle) bool {
	o := r.Intersect(at)
	for y := o.Min.Y; y < o.Max.Y; y++ {
		for x := o.Min.X; x < o.Max.X; x++ {
			if m.NRGBAAt(x-at.Min.X, y-at.Min.Y).A != 0 {
				return false
			}
		}
	}
	return true
}

func copyFile(t *testing.T, name, dir string) {
	t.Helper()
	body, err := fs.ReadFile(repo, name)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

// scaleRect is r at k times its size.
func scaleRect(r image.Rectangle, k int) image.Rectangle {
	return image.Rect(r.Min.X*k, r.Min.Y*k, r.Max.X*k, r.Max.Y*k)
}

// TestMemberBanner: EoW Member is the supplied banner scaled with a smoothing filter to each size,
// so the words stay legible at 1x: the 1x holds the banner's white lettering and its blue face in
// bulk, and its edges are smoothed, with more than the handful of colours a nearest-neighbour copy
// of a 24-pixel master would hold.
func TestMemberBanner(t *testing.T) {
	files, err := compose(repo)
	if err != nil {
		t.Fatal(err)
	}
	for suffix, size := range sizes {
		m := decode(t, "eow-member"+suffix, files[path.Join(outDir, "eow-member"+suffix+".png")])
		if m.Rect.Size() != size {
			t.Fatalf("eow-member%s is %v, want %v", suffix, m.Rect.Size(), size)
		}
		white, blue := 0, 0
		colours := map[color.NRGBA]bool{}
		for y := range m.Rect.Dy() {
			for x := range m.Rect.Dx() {
				c := m.NRGBAAt(x, y)
				colours[c] = true
				switch {
				case c.A == 255 && c.R > 215 && c.G > 215 && c.B > 215:
					white++
				case c.A == 255 && c.B > c.R+40 && c.B > c.G+20:
					blue++
				}
			}
		}
		area := size.X * size.Y
		if white < area/25 || blue < area/5 || len(colours) < 100 {
			t.Errorf("eow-member%s: %d white and %d blue pixels of %d and %d colours; the lettering or the face is missing", suffix, white, blue, area, len(colours))
		}
	}
}

// TestFounderBanner: EoW Founder is the Member banner recoloured, so the two read as a pair at
// every size. The Founder carries a gold frame around a black face and no blue; its logo (the left
// 40 per cent) is white where Member's is white, and its second word fills about as much of its
// column with white as Member's does, so the two labels weigh the same.
func TestFounderBanner(t *testing.T) {
	files, err := compose(repo)
	if err != nil {
		t.Fatal(err)
	}
	isWhite := func(c color.NRGBA) bool { return c.A == 255 && c.R > 215 && c.G > 215 && c.B > 215 }
	for suffix, size := range sizes {
		f := decode(t, "eow-founder"+suffix, files[path.Join(outDir, "eow-founder"+suffix+".png")])
		m := decode(t, "eow-member"+suffix, files[path.Join(outDir, "eow-member"+suffix+".png")])
		if f.Rect.Size() != size {
			t.Fatalf("eow-founder%s is %v, want %v", suffix, f.Rect.Size(), size)
		}
		gold, black, blue := 0, 0, 0
		for y := range size.Y {
			for x := range size.X {
				c := f.NRGBAAt(x, y)
				switch {
				case c.A == 255 && c.R > 170 && c.G > 120 && c.B < 90:
					gold++
				case c.A == 255 && c.R < 30 && c.G < 30 && c.B < 30:
					black++
				case c.A == 255 && int(c.B) > int(c.R)+60:
					blue++
				}
			}
		}
		area := size.X * size.Y
		if gold < area/16 || black < area/5 || blue > 0 {
			t.Errorf("eow-founder%s: %d gold, %d black and %d blue pixels of %d; want a gold frame round a black face", suffix, gold, black, blue, area)
		}
		// Each white pixel of Member's logo is white or nearly so in Founder's.
		logo := image.Rect(size.X/20, size.Y/6, size.X*2/5, size.Y*5/6)
		whiteM, whiteBoth := 0, 0
		for y := logo.Min.Y; y < logo.Max.Y; y++ {
			for x := logo.Min.X; x < logo.Max.X; x++ {
				if isWhite(m.NRGBAAt(x, y)) {
					whiteM++
					if c := f.NRGBAAt(x, y); c.R > 150 && c.G > 150 && c.B > 150 {
						whiteBoth++
					}
				}
			}
		}
		if whiteM == 0 || float64(whiteBoth) < 0.9*float64(whiteM) {
			t.Errorf("eow-founder%s: %d of Member's %d white logo pixels are white in Founder", suffix, whiteBoth, whiteM)
		}
		// The second word: the lower half of the label column.
		word := image.Rect(size.X*2/5, size.Y*11/20, size.X*17/20, size.Y*9/10)
		count := func(img *image.NRGBA) (n int) {
			for y := word.Min.Y; y < word.Max.Y; y++ {
				for x := word.Min.X; x < word.Max.X; x++ {
					if c := img.NRGBAAt(x, y); c.R > 170 && c.G > 170 && c.B > 170 {
						n++
					}
				}
			}
			return n
		}
		if fw, mw := count(f), count(m); float64(fw) < 0.75*float64(mw) || float64(fw) > 1.25*float64(mw) {
			t.Errorf("eow-founder%s: %d white pixels in the second word against Member's %d", suffix, fw, mw)
		}
	}
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range in.badges {
		if b.ID == "eow-founder" && !b.wholeArt() {
			t.Errorf("eow-founder art is %v, want the whole-badge banner", b.Art)
		}
		if b.ID == "eow-founder" && b.Art != nil && b.Art.Src != "tools/art/src/eow-founder-banner.png" {
			t.Errorf("eow-founder art is %s", b.Art.Src)
		}
	}
}

// TestSuppliedArtRefused: art that is missing, not a PNG or put to an unknown use is refused with
// its badge named.
func TestSuppliedArtRefused(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{manifestPath, stickersManifestPath, iconsPath, fontPath, stylePath} {
		copyFile(t, name, dir)
	}
	in, err := load(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range in.badges {
		copyFile(t, in.masterPaths[b.Icon], dir)
	}
	// No art files at all: the first badge that names one fails, by name.
	var out, errs bytes.Buffer
	if code := run([]string{"-root", dir}, &out, &errs); code == 0 || !strings.Contains(errs.String(), "tools/art/src/") {
		t.Errorf("art missing: exit %d, %q", code, errs.String())
	}
	for _, b := range in.badges {
		if b.Art != nil {
			copyFile(t, b.Art.Src, dir)
		}
	}
	bad := in.badges[0]
	bad.Art = &art{Src: "tools/art/src/eow-member.png", Use: "frame"}
	if _, err := in.draw(bad); err == nil || !strings.Contains(err.Error(), bad.ID) {
		t.Errorf("an unknown use: %v", err)
	}
}
