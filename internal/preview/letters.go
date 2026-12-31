package preview

import (
	"cmp"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/norm"

	"github.com/past5/communitytokens.org/web"
)

// The letters. Names and titles are other people's words in any script, and the site's fonts have the
// Latin, Greek and Cyrillic ones. Words with a letter that a font lacks are set in the other font or
// left out whole, since a name with holes in it is worse than another name.

// pixelFont is the site's font for names, which draws every letter as squares on one grid of about 92
// units, 1000 to the em (tools/cmd/badges reads its sister the same way). plainFont is the one for lines.
var (
	pixelFont = mustFont("fonts/PixelifyCT.ttf")
	plainFont = mustFont("fonts/VT323-Regular.ttf")
)

func mustFont(name string) *sfnt.Font {
	raw, err := web.File(name)
	if err != nil {
		panic(err) // compiled in, and every test of this package reads both
	}
	f, err := opentype.Parse(raw)
	if err != nil {
		panic(err) // as above
	}
	return f
}

func has(f *sfnt.Font, r rune) bool {
	i, err := f.GlyphIndex(nil, r)
	return err == nil && i != 0
}

// words are the words of s that font f can draw: signs that it lacks, such as emoji, are left out, and
// letters of another width or style become plain ones. It is empty when f lacks a letter or a number, or
// when no word is left.
func words(f *sfnt.Font, s string) string {
	var b strings.Builder
	for _, r := range norm.NFC.String(s) {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.M):
		case has(f, r):
			b.WriteRune(r)
		default:
			plain := norm.NFKC.String(string(r))
			ok := true
			for _, p := range plain {
				ok = ok && has(f, p)
			}
			switch {
			case ok:
				b.WriteString(plain)
			case unicode.IsLetter(r), unicode.IsNumber(r):
				return ""
			default:
				b.WriteByte(' ')
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Name is how a name is lettered: in its own words, or as plain, the name of a to z, digits and hyphens
// that every box and entry has, when the site's letters cannot write it.
func Name(name, plain string) string {
	if w := words(pixelFont, name); w != "" {
		return w
	}
	return plain
}

// glyph is a letter in thirds of a dot, since a few letters, such as the Russian a, have finer parts than
// a dot. Its rows run from top, counted upwards from the line it stands on.
type glyph struct {
	w, h, top int
	ink       []bool
}

const (
	third        = 3     // in a dot, and what follows counts in thirds
	letterGap    = third // between two letters
	wordGap      = 4 * third
	capital      = 7 * third // the height of a capital
	gridPitch    = 92.0      // font units in a dot
	gridBaseline = 12.0      // font units from the line down to where the lowest row of a capital ends
	sample       = 4         // pixels in a third while a letter is read
)

// lettering reads letters off the pixel font.
type lettering struct {
	face  font.Face
	heavy int // thirds of a dot by which each letter is widened, for a title on a picture
	least int // the fewest pixels in a dot that largest goes down to, 3 when 0
	seen  map[rune]glyph
}

func newLettering() (*lettering, error) {
	face, err := opentype.NewFace(pixelFont, &opentype.FaceOptions{Size: sample * third * 1000 / gridPitch, DPI: 72})
	return &lettering{face: face, seen: map[rune]glyph{}}, err
}

// glyph samples a letter at the middle of each of its thirds.
func (l *lettering) glyph(r rune) glyph {
	if g, ok := l.seen[r]; ok {
		return g
	}
	g := glyph{}
	at, mask, corner, _, ok := l.face.Glyph(fixed.Point26_6{}, r)
	if ok && !at.Empty() {
		const below = sample * third * gridBaseline / gridPitch
		g.top = int(math.Round((below - float64(at.Min.Y)) / sample))
		g.w = max(1, (at.Dx()+sample/2)/sample)
		g.h = max(1, g.top+int(math.Round((float64(at.Max.Y)-below)/sample)))
		g.ink = make([]bool, g.w*g.h)
		for y := range g.h {
			for x := range g.w {
				px := image.Pt(at.Min.X+(2*x+1)*at.Dx()/(2*g.w), int(math.Round(below))+(y-g.top)*sample+sample/2)
				if px.In(at) {
					_, _, _, a := mask.At(corner.X+px.X-at.Min.X, corner.Y+px.Y-at.Min.Y).RGBA()
					g.ink[y*g.w+x] = a > 0x7fff
				}
			}
		}
	}
	if l.heavy > 0 && g.w > 0 {
		g = g.widened(l.heavy)
	}
	l.seen[r] = g
	return g
}

// widened is the letter with each part of it reaching so many thirds further to the right, as pixel fonts
// make their bold.
func (g glyph) widened(by int) glyph {
	out := glyph{w: g.w + by, h: g.h, top: g.top, ink: make([]bool, (g.w+by)*g.h)}
	for y := range g.h {
		for x := range g.w {
			for i := range by + 1 {
				if g.ink[y*g.w+x] {
					out.ink[y*out.w+x+i] = true
				}
			}
		}
	}
	return out
}

// width is how many thirds a line of words takes.
func (l *lettering) width(s string) int {
	n := 0
	for _, r := range s {
		if r == ' ' {
			n += wordGap - letterGap
			continue
		}
		n += l.glyph(r).w + letterGap
	}
	return max(0, n-letterGap)
}

// wrap breaks s into lines of at most room dots, at the spaces, and inside a word that is longer than a
// line. broken says that one was.
func wrap(s string, room int, width func(string) int) (lines []string, broken bool) {
	line := ""
	for word := range strings.FieldsSeq(s) {
		if both := strings.TrimSpace(line + " " + word); width(both) <= room {
			line = both
			continue
		}
		if line != "" {
			lines = append(lines, line)
		}
		for width(word) > room {
			cut := 0
			for i := range word {
				if i > 0 && width(word[:i]) > room {
					break
				}
				cut = i
			}
			if cut == 0 {
				_, cut = utf8.DecodeRuneInString(word)
			}
			lines, word, broken = append(lines, word[:cut]), word[cut:], true
		}
		line = word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines, broken
}

// even is wrap with lines of much the same length, so that no word stands alone below a full line.
func even(s string, room int, width func(string) int) (lines []string, broken bool) {
	lines, broken = wrap(s, room, width)
	for less := room * 19 / 20; !broken && len(lines) > 1 && less > room/2; less -= max(1, room/20) {
		narrow, cut := wrap(s, less, width)
		if cut || len(narrow) > len(lines) {
			break
		}
		lines = narrow
	}
	return lines, broken
}

// shorten cuts lines down to n, and the last one ends in dots when something went.
func shorten(lines []string, n, room int, width func(string) int) []string {
	if len(lines) <= n {
		return lines
	}
	lines = lines[:n]
	last := []rune(lines[n-1])
	for len(last) > 0 && width(string(last)+"...") > room {
		last = last[:len(last)-1]
	}
	lines[n-1] = strings.TrimSpace(string(last)) + "..."
	return lines
}

// title is a name in large letters, ready to draw.
type title struct {
	from        *lettering
	lines       []string
	dot         int // pixels in a dot
	above, step int // thirds over the first line that letters stand on, and from one line to the next
	below       int
	W, H        int // in pixels, the edge around the letters included
	middle      int // the width in pixels in whose middle each line stands, or 0 to begin them all at the left
}

// edge is the width of the dark line around the letters, and depth how far they stand out below it.
func (t title) edge() int  { return max(2, t.dot/3) }
func (t title) depth() int { return max(2, t.dot*2/5) }

// largest letters s as large as the room allows, in at most four lines: from dot pixels in a dot down to
// l.least. It breaks a word only when the smallest letters leave no other way.
func (l *lettering) largest(s string, room image.Point, dot int) title {
	above, below := 0, 0
	for _, r := range s {
		g := l.glyph(r)
		above, below = max(above, g.top), max(below, g.h-g.top)
	}
	least := cmp.Or(l.least, 3)
	t := title{from: l, above: above, below: below, step: above + below + 2*third}
	for t.dot = max(dot, least); ; t.dot-- {
		pad := 2*t.edge() + t.depth()
		across := (room.X - pad) * third / t.dot
		lines, broken := even(s, across, l.width)
		fits := min(4, ((room.Y-pad)*third/t.dot-above-below)/t.step+1)
		if t.dot == least {
			lines = shorten(lines, max(1, fits), across, l.width)
		} else if broken && t.dot > least+1 || len(lines) > fits {
			continue
		}
		t.lines = lines
		for _, line := range lines {
			t.W = max(t.W, l.width(line)*t.dot/third+2*t.edge())
		}
		t.H = (above+below+(len(lines)-1)*t.step)*t.dot/third + pad
		return t
	}
}

// ramp colours letters from top to bottom, and the side that they show below.
type ramp struct {
	top, middle, bottom, side color.RGBA
}

var (
	gold = ramp{color.RGBA{255, 255, 255, 255}, color.RGBA{255, 226, 108, 255}, color.RGBA{255, 150, 28, 255}, color.RGBA{104, 24, 24, 255}}
	ice  = ramp{color.RGBA{255, 255, 255, 255}, color.RGBA{160, 208, 255, 255}, color.RGBA{190, 120, 255, 255}, color.RGBA{58, 24, 120, 255}}
	ink  = color.RGBA{5, 5, 26, 255}
)

// bayer are the shares at which the grains of a square of four by four turn from one colour to the next.
var bayer = func() (out [4][4]float64) {
	for y, row := range [4][4]float64{{0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5}} {
		for x, v := range row {
			out[y][x] = v/16 + 1.0/32
		}
	}
	return out
}()

// at is the colour at part of the way down, 0 to 1, for the grain x, y. Between two colours it mixes
// grains of both, as the names on our own boxes do.
func (c ramp) at(part float64, x, y int) color.RGBA {
	grain := bayer[y&3][x&3]
	switch {
	case part < 0.16:
		return c.top
	case part < 0.55:
		if (part-0.16)/0.39 > grain {
			return c.middle
		}
		return c.top
	case part < 0.92:
		if (part-0.55)/0.37 > grain {
			return c.bottom
		}
		return c.middle
	}
	return c.bottom
}

// each calls paint with the place of each piece of a letter, for the title with its upper left corner at p, and the
// row of thirds that it stands in.
func (t title) each(p image.Point, paint func(cell image.Rectangle, row int)) {
	for i, line := range t.lines {
		x, in := 0, t.edge()
		if t.middle > 0 {
			in = (t.middle - t.from.width(line)*t.dot/third) / 2
		}
		for _, r := range line {
			if r == ' ' {
				x += wordGap - letterGap
				continue
			}
			g := t.from.glyph(r)
			for gy := range g.h {
				for gx := range g.w {
					if g.ink[gy*g.w+gx] {
						row := t.above - g.top + gy
						y := i*t.step + row
						cell := image.Rect((x+gx)*t.dot/third, y*t.dot/third, (x+gx+1)*t.dot/third, (y+1)*t.dot/third)
						paint(cell.Add(p).Add(image.Pt(in, t.edge())), row)
					}
				}
			}
			x += g.w + letterGap
		}
	}
}

// flat letters the title in one colour, without an edge.
func (t title) flat(to *image.RGBA, p image.Point, c color.RGBA) {
	t.each(p, func(cell image.Rectangle, _ int) { fill(to, cell, c) })
}

// draw letters the title with its upper left corner at p.
func (t title) draw(to *image.RGBA, p image.Point, c ramp) {
	t.each(p, func(cell image.Rectangle, _ int) {
		cell.Max.Y += t.depth()
		fill(to, cell.Inset(-t.edge()), ink)
	})
	t.each(p, func(cell image.Rectangle, _ int) { fill(to, cell.Add(image.Pt(0, t.depth())), c.side) })
	t.each(p, func(cell image.Rectangle, row int) {
		const grain = 2
		for y := cell.Min.Y; y < cell.Max.Y; y++ {
			// Accents over a capital and tails under the line take the colours of its ends.
			part := (float64(row-(t.above-capital)) + float64(y-cell.Min.Y)*third/float64(t.dot)) / capital
			for x := cell.Min.X; x < cell.Max.X; x++ {
				to.SetRGBA(x, y, c.at(part, x/grain, y/grain))
			}
		}
	})
}

func fill(to *image.RGBA, r image.Rectangle, c color.RGBA) {
	draw.Draw(to, r, image.NewUniform(c), image.Point{}, draw.Src)
}

// plain is a line of text in small letters.
type plain struct {
	face font.Face
	size int
}

// plainIn is the face for s: the one for lines, or the pixel font at the same height for words that it
// lacks, such as Russian ones. It says no words when both lack some.
func plainIn(s string, size int) (plain, string, error) {
	f, w := plainFont, words(plainFont, s)
	scale := float64(size)
	if w == "" {
		if f, w = pixelFont, words(pixelFont, s); w == "" {
			return plain{}, "", nil
		}
		scale *= 0.78
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: scale, DPI: 72})
	return plain{face, size}, w, err
}

func (p plain) width(s string) int { return font.MeasureString(p.face, s).Ceil() }

// draw writes s with its upper left corner at at, and a shadow under it.
func (p plain) draw(to *image.RGBA, at image.Point, s string, c color.RGBA) {
	by := max(1, p.size/13)
	p.flat(to, at.Add(image.Pt(by, by)), s, color.RGBA{5, 6, 42, 255})
	p.flat(to, at, s, c)
}

func (p plain) flat(to *image.RGBA, at image.Point, s string, c color.RGBA) {
	d := font.Drawer{Dst: to, Src: image.NewUniform(c), Face: p.face, Dot: fixed.P(at.X, at.Y+p.size*4/5)}
	d.DrawString(s)
}
