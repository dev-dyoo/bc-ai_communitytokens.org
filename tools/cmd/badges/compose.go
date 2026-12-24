package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// The files the composer reads and writes, as paths from the repository root.
const (
	manifestPath = "internal/badges/badges.json"
	iconsPath    = "web/img/icons/icons.json"
	fontPath     = "web/fonts/PixelifySans.ttf"
	stylePath    = "web/style.css"
	outDir       = "web/img/badges"
)

// A badge at 1x: an 88×31 face inside a two-ring frame, the 24×24 icon master at the left, and the
// label in white beside it. Letters stand one pixel apart and words three.
const (
	badgeW, badgeH = 88, 31
	iconSize       = 24
	letterGap      = 1
	wordGap        = 3
	textColour     = "white"
)

var (
	// face is the badge inside the frame.
	face = image.Rect(2, 2, badgeW-2, badgeH-2)
	// iconAt is the master's top-left corner, a pixel in from the frame.
	iconAt = image.Pt(3, 3)
	// column is where the label stands beside the icon: a pixel clear of the icon and of the frame.
	column = image.Rect(iconAt.X+iconSize+1, face.Min.Y, face.Max.X-1, face.Max.Y)
	// baselines are the rows the label's lines sit on, by the number of lines. A capital is seven
	// pixels tall, so two lines of capitals span rows 7 to 23 and centre on the face.
	baselines = map[int][]int{1: {18}, 2: {13, 23}}
	// scales are the files written for each badge: the 1x and its nearest-neighbour 2x and 4x.
	scales = []struct {
		suffix string
		k      int
	}{{"", 1}, {"@2x", 2}, {"@4x", 4}}
)

// A theme is how a badge draws the theme its manifest entry names, in style.css colours: the face,
// and the frame's inner ring along the top and left, then along the bottom and right. Cobalt,
// purple, teal and black fill the face inside the grey bevel. Gold follows EoW Founder on Ryan's
// sheet, a black face inside a gold frame, so the gold stays bright and the label stays white.
type theme struct {
	face  string
	inner [2]string
}

var (
	bevel  = [2]string{"light", "shade"}
	themes = map[string]theme{
		"cobalt": {"cobalt", bevel},
		"purple": {"purple", bevel},
		"teal":   {"teal", bevel},
		"black":  {"black", bevel},
		"gold":   {"black", [2]string{"gold", "gold"}},
	}
)

// The uses of supplied art (internal/badges.Art): artBadge scales the art to the whole badge image
// at each size; artMark draws it, scaled once to fit, at the left of a composed badge in place of
// the 24×24 icon.
const (
	artBadge = "badge"
	artMark  = "mark"
)

// A mark stands in the box beside the frame's inner ring, no wider than markMaxW and no taller than
// markMaxH, and the label takes the column to its right.
const (
	markMaxW = 40
	markMaxH = 25
)

// art is the supplied artwork a badge's image is made from: a PNG under tools/art/src.
type art struct {
	Src string `json:"src"`
	Use string `json:"use"`
}

// badge is what the composer reads from the manifest; internal/badges reads the rest and checks
// the whole entry.
type badge struct {
	ID    string   `json:"id"`
	Lines []string `json:"lines"`
	Icon  string   `json:"icon"`
	Theme string   `json:"theme"`
	Art   *art     `json:"art"`
}

// wholeArt reports whether the badge's image is its supplied art, scaled, with nothing composed.
func (b badge) wholeArt() bool { return b.Art != nil && b.Art.Use == artBadge }

// inputs are everything a badge or modality sticker is composed from.
type inputs struct {
	badges      []badge
	stickers    []sticker
	palette     map[string]color.NRGBA // style.css :root colours by name, without the "--"
	masters     map[string]*image.NRGBA
	masterPaths map[string]string
	arts        map[string]*image.NRGBA // supplied art by source path
	font        *pixelFont
}

// placed is one line of the label, set at its place on the badge: mask is 255 where a letter has
// a pixel and 0 elsewhere.
type placed struct {
	text string
	mask *image.Alpha
}

// layout is where a badge's parts go.
type layout struct {
	icon  image.Rectangle // the 24×24 square the master is drawn in
	inner image.Rectangle // the face
	lines []placed
}

// compose returns each badge image the manifest calls for, by its path from the repository root.
func compose(repo fs.FS) (map[string][]byte, error) {
	in, err := load(repo)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, b := range in.badges {
		var m *image.NRGBA
		if !b.wholeArt() {
			if m, err = in.draw(b); err != nil {
				return nil, err
			}
		} else if _, err := in.draw(b); err != nil {
			return nil, err // refuses a use the composer lacks
		}
		for _, s := range scales {
			var img *image.NRGBA
			if b.wholeArt() {
				img = resample(in.arts[b.Art.Src], badgeW*s.k, badgeH*s.k)
			} else {
				img = scale(m, s.k)
			}
			body, err := encode(img)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", b.ID, err)
			}
			out[path.Join(outDir, b.ID+s.suffix+".png")] = body
		}
	}
	for _, st := range in.stickers {
		m, err := in.drawSticker(st)
		if err != nil {
			return nil, err
		}
		for _, s := range scales {
			body, err := encode(scale(m, s.k))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", st.ID, err)
			}
			out[path.Join(outDir, st.ID+s.suffix+".png")] = body
		}
	}
	return out, nil
}

// load reads the manifest, the icon masters the badges draw, the palette and the label font.
func load(repo fs.FS) (*inputs, error) {
	in := &inputs{masters: map[string]*image.NRGBA{}, masterPaths: map[string]string{}, arts: map[string]*image.NRGBA{}}
	if err := readJSON(repo, manifestPath, &in.badges); err != nil {
		return nil, err
	}
	if err := readJSON(repo, stickersManifestPath, &in.stickers); err != nil {
		return nil, err
	}
	var icons []struct {
		ID     string `json:"id"`
		Master string `json:"master"`
	}
	if err := readJSON(repo, iconsPath, &icons); err != nil {
		return nil, err
	}
	for _, ic := range icons {
		if !strings.HasPrefix(ic.Master, "/img/icons/") {
			return nil, fmt.Errorf("%s: %s: master %q is outside /img/icons/", iconsPath, ic.ID, ic.Master)
		}
		in.masterPaths[ic.ID] = "web" + ic.Master
	}
	for _, b := range in.badges {
		if b.ID == "" || b.Icon == "" || b.Theme == "" || len(b.Lines) == 0 {
			return nil, fmt.Errorf("%s: an entry lacks its id, lines, icon or theme", manifestPath)
		}
		if b.Art != nil && in.arts[b.Art.Src] == nil {
			a, err := readArt(repo, b.Art.Src)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", b.ID, err)
			}
			in.arts[b.Art.Src] = a
		}
		if in.masters[b.Icon] != nil {
			continue
		}
		name, ok := in.masterPaths[b.Icon]
		if !ok {
			return nil, fmt.Errorf("%s: icon %q is not in %s", b.ID, b.Icon, iconsPath)
		}
		m, err := readMaster(repo, name)
		if err != nil {
			return nil, err
		}
		in.masters[b.Icon] = m
	}
	css, err := fs.ReadFile(repo, stylePath)
	if err != nil {
		return nil, err
	}
	if in.palette, err = rootColours(string(css)); err != nil {
		return nil, err
	}
	ttf, err := fs.ReadFile(repo, fontPath)
	if err != nil {
		return nil, err
	}
	if in.font, err = parseFont(ttf); err != nil {
		return nil, fmt.Errorf("%s: %w", fontPath, err)
	}
	return in, nil
}

func readJSON(repo fs.FS, name string, v any) error {
	body, err := fs.ReadFile(repo, name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// readMaster reads a 24×24 icon master whose pixels are clear or opaque, so the icon stays crisp.
func readMaster(repo fs.FS, name string) (*image.NRGBA, error) {
	body, err := fs.ReadFile(repo, name)
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	r := src.Bounds()
	if r.Dx() != iconSize || r.Dy() != iconSize {
		return nil, fmt.Errorf("%s is %v, want %d×%d", name, r.Size(), iconSize, iconSize)
	}
	m := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	for y := range iconSize {
		for x := range iconSize {
			c, _ := color.NRGBAModel.Convert(src.At(r.Min.X+x, r.Min.Y+y)).(color.NRGBA)
			if c.A != 0 && c.A != 255 {
				return nil, fmt.Errorf("%s: pixel (%d,%d) is part clear", name, x, y)
			}
			m.SetNRGBA(x, y, c)
		}
	}
	return m, nil
}

// readArt reads a supplied artwork, in any colours and with its alpha channel.
func readArt(repo fs.FS, name string) (*image.NRGBA, error) {
	body, err := fs.ReadFile(repo, name)
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	r := src.Bounds()
	m := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := range r.Dy() {
		for x := range r.Dx() {
			c, _ := color.NRGBAModel.Convert(src.At(r.Min.X+x, r.Min.Y+y)).(color.NRGBA)
			m.SetNRGBA(x, y, c)
		}
	}
	return m, nil
}

var (
	rootBlock  = regexp.MustCompile(`(?s):root\s*\{(.*?)\}`)
	rootColour = regexp.MustCompile(`--([a-z0-9-]+):\s*#([0-9a-fA-F]{6})\s*;`)
)

// rootColours reads the colours style.css names in :root.
func rootColours(css string) (map[string]color.NRGBA, error) {
	root := rootBlock.FindStringSubmatch(css)
	if root == nil {
		return nil, fmt.Errorf("%s has no :root block", stylePath)
	}
	out := map[string]color.NRGBA{}
	for _, m := range rootColour.FindAllStringSubmatch(root[1], -1) {
		var r, g, b uint8
		if _, err := fmt.Sscanf(strings.ToLower(m[2]), "%02x%02x%02x", &r, &g, &b); err != nil {
			return nil, fmt.Errorf("%s: --%s: %w", stylePath, m[1], err)
		}
		out[m[1]] = color.NRGBA{r, g, b, 255}
	}
	return out, nil
}

// setLine sets a line of text at the origin, its baseline on row 0.
func (in *inputs) setLine(text string) (*image.Alpha, error) {
	return in.setLineSpaced(text, letterGap, nil)
}

// squareB is a B that reads as one at seven pixels tall: square left corners and a whole middle bar.
// The font's own reads as a G when the word gives no help. squareBs names the badges set with it;
// the rest keep the font's, so their images stay as they are.
var (
	squareB  = &bitmap{w: 5, h: 7, top: 6, ink: inkOf("####.#...##...#####.#...##...#####.")}
	squareBs = map[string]bool{"transcribe-bot": true}
)

func inkOf(s string) []bool {
	out := make([]bool, len(s))
	for i := range s {
		out[i] = s[i] == '#'
	}
	return out
}

// setLineSpaced is setLine with the letters gap pixels apart, and with bigB for a B unless it is nil.
func (in *inputs) setLineSpaced(text string, gap int, bigB *bitmap) (*image.Alpha, error) {
	type letter struct {
		x int
		b bitmap
	}
	var letters []letter
	x, top, bottom := 0, 0, 0
	for i, r := range []rune(text) {
		if i > 0 {
			x += gap
		}
		if r == ' ' {
			x += wordGap - 2*gap
			continue
		}
		b, err := in.font.bitmap(r)
		if err != nil {
			return nil, fmt.Errorf("line %q: %w", text, err)
		}
		if r == 'B' && bigB != nil {
			b = *bigB
		}
		letters = append(letters, letter{x, b})
		top, bottom = min(top, -b.top), max(bottom, b.h-b.top)
		x += b.w
	}
	m := image.NewAlpha(image.Rect(0, top, x, bottom))
	for _, l := range letters {
		for y := range l.b.h {
			for bx := range l.b.w {
				if l.b.at(bx, y) {
					m.SetAlpha(l.x+bx, y-l.b.top, color.Alpha{255})
				}
			}
		}
	}
	return m, nil
}

// at moves a set line so its left edge is on x and its baseline on row y.
func at(m *image.Alpha, x, y int) *image.Alpha {
	m.Rect = m.Rect.Add(image.Pt(x, y))
	return m
}

// layout places the icon and the label's lines. Each line is centred in the column beside the
// icon. A second line too wide for the column runs under the icon instead, centred on the face,
// and the icon rises to the top of the face to make room; a label that fits neither way is
// refused, with the line and its width named.
func (in *inputs) layout(b badge) (layout, error) {
	n := len(b.Lines)
	if n < 1 || n > 2 {
		return layout{}, fmt.Errorf("%s: %d lines; a badge takes one or two", b.ID, n)
	}
	master, ok := in.masters[b.Icon]
	if !ok {
		return layout{}, fmt.Errorf("%s: icon %q is not loaded", b.ID, b.Icon)
	}
	l := layout{icon: image.Rectangle{Min: iconAt, Max: iconAt.Add(image.Pt(iconSize, iconSize))}, inner: face}
	column, mark := column, b.Art != nil && b.Art.Use == artMark
	if mark {
		a := in.arts[b.Art.Src]
		w, h := markMaxW, a.Rect.Dy()*markMaxW/a.Rect.Dx()
		if h > markMaxH {
			w, h = a.Rect.Dx()*markMaxH/a.Rect.Dy(), markMaxH
		}
		y := face.Min.Y + (face.Dy()-h)/2
		l.icon = image.Rect(iconAt.X, y, iconAt.X+w, y+h)
		column = image.Rect(l.icon.Max.X+1, face.Min.Y, face.Max.X-1, face.Max.Y)
	}
	masks := make([]*image.Alpha, n)
	var bigB *bitmap
	if squareBs[b.ID] {
		bigB = squareB
	}
	for i, text := range b.Lines {
		m, err := in.setLineSpaced(text, letterGap, bigB)
		if err != nil {
			return layout{}, fmt.Errorf("%s: %w", b.ID, err)
		}
		masks[i] = m
	}
	under := !mark && n == 2 && masks[0].Rect.Dx() <= column.Dx() && masks[1].Rect.Dx() > column.Dx()
	for i, m := range masks {
		w := m.Rect.Dx()
		switch {
		case w <= column.Dx():
			masks[i] = at(m, column.Min.X+(column.Dx()-w)/2, baselines[n][i])
		case under:
			// Lift the icon so its first opaque row is the face's top row, and set the line a
			// row below its last opaque row.
			first, last := inkRows(master)
			l.icon = l.icon.Add(image.Pt(0, face.Min.Y-iconAt.Y-first))
			room := image.Rect(face.Min.X+1, l.icon.Min.Y+last+2, face.Max.X-1, face.Max.Y)
			m = at(m, room.Min.X+(room.Dx()-w)/2, room.Min.Y-m.Rect.Min.Y)
			if w > room.Dx() || m.Rect.Max.Y > room.Max.Y {
				return layout{}, fmt.Errorf("%s: line %q is %d px wide; it fits neither the %d px beside the icon nor the room under it", b.ID, b.Lines[i], w, column.Dx())
			}
			masks[i] = m
		default:
			return layout{}, fmt.Errorf("%s: line %q is %d px wide; the column beside the icon holds %d px", b.ID, b.Lines[i], w, column.Dx())
		}
	}
	for i, m := range masks {
		l.lines = append(l.lines, placed{text: b.Lines[i], mask: m})
	}
	return l, nil
}

// inkRows are the first and last rows of a master that hold an opaque pixel.
func inkRows(m *image.NRGBA) (first, last int) {
	first, last = m.Rect.Dy(), -1
	for y := range m.Rect.Dy() {
		for x := range m.Rect.Dx() {
			if m.NRGBAAt(x, y).A != 0 {
				first, last = min(first, y), max(last, y)
				break
			}
		}
	}
	return first, last
}

// draw composes a badge at 1x: Windows 98's raised bevel (white over black outside, the theme's
// inner ring inside), the theme's face, the icon master as drawn, and the label.
func (in *inputs) draw(b badge) (*image.NRGBA, error) {
	if b.Art != nil && b.Art.Use != artBadge && b.Art.Use != artMark {
		return nil, fmt.Errorf("%s: art use %q; the composer has %q and %q", b.ID, b.Art.Use, artBadge, artMark)
	}
	if b.wholeArt() {
		return resample(in.arts[b.Art.Src], badgeW, badgeH), nil
	}
	l, err := in.layout(b)
	if err != nil {
		return nil, err
	}
	th, ok := themes[b.Theme]
	if !ok {
		return nil, fmt.Errorf("%s: the composer has no theme %q", b.ID, b.Theme)
	}
	colours := map[string]color.NRGBA{}
	for _, name := range []string{"white", "black", textColour, th.face, th.inner[0], th.inner[1]} {
		c, ok := in.palette[name]
		if !ok {
			return nil, fmt.Errorf("%s: %s :root names no --%s", b.ID, stylePath, name)
		}
		colours[name] = c
	}
	m := image.NewNRGBA(image.Rect(0, 0, badgeW, badgeH))
	fill := func(r image.Rectangle, c color.NRGBA) {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				m.SetNRGBA(x, y, c)
			}
		}
	}
	for ring, c := range [][2]string{{"white", "black"}, th.inner} {
		r := m.Rect.Inset(ring)
		fill(r, colours[c[1]])                                                  // bottom and right
		fill(image.Rect(r.Min.X, r.Min.Y, r.Max.X-1, r.Max.Y-1), colours[c[0]]) // top and left
	}
	fill(l.inner, colours[th.face])
	master := in.masters[b.Icon]
	if b.Art != nil {
		in.drawMark(m, resample(in.arts[b.Art.Src], l.icon.Dx(), l.icon.Dy()), l.icon.Min, colours[th.face])
		master = image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	}
	for y := range iconSize {
		for x := range iconSize {
			c := master.NRGBAAt(x, y)
			if c.A == 0 {
				continue
			}
			p := l.icon.Min.Add(image.Pt(x, y))
			if !p.In(l.inner) {
				return nil, fmt.Errorf("%s: the icon's pixel (%d,%d) falls outside the face", b.ID, x, y)
			}
			m.SetNRGBA(p.X, p.Y, c)
		}
	}
	for _, line := range l.lines {
		r := line.mask.Rect
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				if line.mask.AlphaAt(x, y).A != 0 {
					m.SetNRGBA(x, y, colours[textColour])
				}
			}
		}
	}
	return m, nil
}

// The mark is scaled down by a factor of 12 or more, which turns the logo's thin white lines grey.
// Levels stretch each channel from markBlack to markWhite back over the full range, so the lines
// read white and the face stays dark.
const (
	markBlack = 48
	markWhite = 176
)

func levels(v uint8) uint8 {
	return uint8(min(max((int(v)-markBlack)*255/(markWhite-markBlack), 0), 255))
}

// drawMark lays the mark on m at its top-left corner at, over the face colour, so a part-clear
// edge blends into the face.
func (in *inputs) drawMark(m, mark *image.NRGBA, at image.Point, face color.NRGBA) {
	for y := range mark.Rect.Dy() {
		for x := range mark.Rect.Dx() {
			c := mark.NRGBAAt(x, y)
			a := int(c.A)
			blend := func(v, f uint8) uint8 { return clamp(int64((int(v)*a + int(f)*(255-a) + 127) / 255)) }
			m.SetNRGBA(at.X+x, at.Y+y, color.NRGBA{blend(levels(c.R), face.R), blend(levels(c.G), face.G), blend(levels(c.B), face.B), 255})
		}
	}
}

// scale enlarges m k times, each pixel a k×k square.
func scale(m *image.NRGBA, k int) *image.NRGBA {
	if k == 1 {
		return m
	}
	out := image.NewNRGBA(image.Rect(0, 0, m.Rect.Dx()*k, m.Rect.Dy()*k))
	for y := range out.Rect.Dy() {
		for x := range out.Rect.Dx() {
			out.SetNRGBA(x, y, m.NRGBAAt(x/k, y/k))
		}
	}
	return out
}

// encode writes m as an indexed PNG, its palette in the order the colours first appear, so the
// same image gives the same bytes.
func encode(m *image.NRGBA) ([]byte, error) {
	index := map[color.NRGBA]uint8{}
	var pal color.Palette
	var next uint8
	r := m.Rect
	out := image.NewPaletted(r, nil)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := m.NRGBAAt(x, y)
			i, ok := index[c]
			if !ok {
				if len(pal) == 256 {
					return encodeRGBA(m)
				}
				i = next
				next++
				index[c] = i
				pal = append(pal, c)
			}
			out.SetColorIndex(x, y, i)
		}
	}
	out.Palette = pal
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeRGBA writes m as a true-colour PNG, for supplied art that smoothing gives more than 256
// colours or part-clear edges.
func encodeRGBA(m *image.NRGBA) ([]byte, error) {
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, m); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
