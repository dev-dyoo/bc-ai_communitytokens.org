package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
)

// The label font is Pixelify Sans, which draws every glyph as squares on one grid: about 92 units
// a square at 1000 units to the em, with the baseline row starting at -12. Each square is a pixel
// of the label at 1x, so a glyph's pixels are its outline sampled at the centre of each square,
// with no antialiasing. TestFontGrid checks that every outline point of the letters the labels use
// lies within gridSlack units of a grid line, so no sample falls near an edge, and holds R and the
// hyphen, which the font draws off that grid, to the pixels they sample to.
const (
	gridPitch    = 92.0
	gridBaseline = -12.0
	gridSlack    = 12.0
)

// pixelFont reads glyph outlines from a TrueType file: the cmap, loca and glyf tables. It takes
// simple glyphs drawn with straight edges, which is how a pixel font draws.
type pixelFont struct {
	cmap  []byte // the Unicode BMP subtable, format 4
	loca  []int
	glyf  []byte
	cache map[rune]bitmap
}

// point is an outline point in font units.
type point struct{ x, y int }

// glyph is a glyph's outline: closed contours of straight edges, and its bounding box.
type glyph struct {
	contours               [][]point
	xMin, yMin, xMax, yMax int
}

// bitmap is a glyph's pixels at 1x, rows from the top. top is the top row's place above the
// baseline: 6 for a capital, whose bottom row sits on the baseline at 0.
type bitmap struct {
	w, h, top int
	ink       []bool
}

func (b bitmap) at(x, y int) bool { return b.ink[y*b.w+x] }

// rows draws the bitmap as text, "#" for ink, for tests and error messages.
func (b bitmap) rows() []string {
	out := make([]string, b.h)
	for y := range b.h {
		var s strings.Builder
		for x := range b.w {
			if b.at(x, y) {
				s.WriteByte('#')
			} else {
				s.WriteByte('.')
			}
		}
		out[y] = s.String()
	}
	return out
}

var errShort = errors.New("the font file is cut short")

func u16(b []byte, off int) (int, error) {
	if off < 0 || off+2 > len(b) {
		return 0, errShort
	}
	return int(binary.BigEndian.Uint16(b[off:])), nil
}

// i16 reads a signed 16-bit field.
func i16(b []byte, off int) (int, error) {
	v, err := u16(b, off)
	if v >= 0x8000 {
		v -= 0x10000
	}
	return v, err
}

func u32(b []byte, off int) (int, error) {
	if off < 0 || off+4 > len(b) {
		return 0, errShort
	}
	return int(binary.BigEndian.Uint32(b[off:])), nil
}

// parseFont finds the tables a pixelFont reads in a TrueType file.
func parseFont(data []byte) (*pixelFont, error) {
	if v, err := u32(data, 0); err != nil || v != 0x10000 {
		return nil, errors.New("not a TrueType font")
	}
	n, err := u16(data, 4)
	if err != nil {
		return nil, err
	}
	tables := map[string][]byte{}
	for i := range n {
		rec := 12 + 16*i
		if rec+16 > len(data) {
			return nil, errShort
		}
		off, _ := u32(data, rec+8)
		size, _ := u32(data, rec+12)
		if off+size > len(data) {
			return nil, errShort
		}
		tables[string(data[rec:rec+4])] = data[off : off+size]
	}
	for _, tag := range []string{"head", "maxp", "cmap", "loca", "glyf"} {
		if tables[tag] == nil {
			return nil, fmt.Errorf("the font has no %s table", tag)
		}
	}
	f := &pixelFont{glyf: tables["glyf"], cache: map[rune]bitmap{}}
	if f.cmap, err = unicodeCmap(tables["cmap"]); err != nil {
		return nil, err
	}
	longLoca, err := u16(tables["head"], 50)
	if err != nil {
		return nil, err
	}
	glyphs, err := u16(tables["maxp"], 4)
	if err != nil {
		return nil, err
	}
	loca := tables["loca"]
	f.loca = make([]int, glyphs+1)
	for i := range f.loca {
		if longLoca == 1 {
			f.loca[i], err = u32(loca, 4*i)
		} else {
			f.loca[i], err = u16(loca, 2*i)
			f.loca[i] *= 2 // the short form stores offsets halved
		}
		if err != nil {
			return nil, err
		}
	}
	return f, nil
}

// unicodeCmap returns the format 4 subtable that maps the Basic Multilingual Plane: Windows
// Unicode (3, 1), or Unicode (0, 3).
func unicodeCmap(cmap []byte) ([]byte, error) {
	n, err := u16(cmap, 2)
	if err != nil {
		return nil, err
	}
	for i := range n {
		platform, _ := u16(cmap, 4+8*i)
		encoding, _ := u16(cmap, 6+8*i)
		off, err := u32(cmap, 8+8*i)
		if err != nil {
			return nil, err
		}
		if (platform == 3 && encoding == 1) || (platform == 0 && encoding == 3) {
			if off >= len(cmap) {
				return nil, errShort
			}
			sub := cmap[off:]
			if format, err := u16(sub, 0); err != nil || format != 4 {
				return nil, errors.New("the font's Unicode cmap is not format 4")
			}
			return sub, nil
		}
	}
	return nil, errors.New("the font maps no Unicode characters")
}

// index returns the glyph index for r; 0 is the missing glyph.
func (f *pixelFont) index(r rune) (int, error) {
	if r < 0 || r > 0xFFFF {
		return 0, nil
	}
	c := int(r)
	segX2, err := u16(f.cmap, 6)
	if err != nil {
		return 0, err
	}
	for s := 0; s < segX2; s += 2 {
		end, err := u16(f.cmap, 14+s)
		if err != nil {
			return 0, err
		}
		if end < c {
			continue
		}
		start, _ := u16(f.cmap, 16+segX2+s)
		delta, _ := u16(f.cmap, 16+2*segX2+s)
		rangeAt := 16 + 3*segX2 + s
		rangeOff, err := u16(f.cmap, rangeAt)
		if err != nil || start > c {
			return 0, err
		}
		if rangeOff == 0 {
			return (c + delta) & 0xFFFF, nil
		}
		g, err := u16(f.cmap, rangeAt+rangeOff+2*(c-start))
		if err != nil || g == 0 {
			return 0, err
		}
		return (g + delta) & 0xFFFF, nil
	}
	return 0, nil
}

// glyph reads r's outline. A rune the font lacks, a composite glyph and a curve are errors: the
// label would be drawn wrong.
func (f *pixelFont) glyph(r rune) (glyph, error) {
	gi, err := f.index(r)
	if err != nil {
		return glyph{}, err
	}
	if gi == 0 || gi+1 >= len(f.loca) {
		return glyph{}, fmt.Errorf("the font has no glyph for %q", r)
	}
	start, end := f.loca[gi], f.loca[gi+1]
	if start > end || end > len(f.glyf) {
		return glyph{}, errShort
	}
	d := f.glyf[start:end]
	if len(d) < 10 {
		return glyph{}, fmt.Errorf("the glyph for %q draws nothing", r)
	}
	var g glyph
	contours, _ := i16(d, 0)
	g.xMin, _ = i16(d, 2)
	g.yMin, _ = i16(d, 4)
	g.xMax, _ = i16(d, 6)
	g.yMax, _ = i16(d, 8)
	if contours <= 0 {
		return glyph{}, fmt.Errorf("the glyph for %q is composite or empty", r)
	}
	ends := make([]int, contours)
	for i := range ends {
		if ends[i], err = u16(d, 10+2*i); err != nil {
			return glyph{}, err
		}
	}
	points := ends[contours-1] + 1
	insLen, err := u16(d, 10+2*contours)
	if err != nil {
		return glyph{}, err
	}
	at := 12 + 2*contours + insLen
	flags := make([]byte, 0, points)
	for len(flags) < points {
		if at >= len(d) {
			return glyph{}, errShort
		}
		fl := d[at]
		at++
		flags = append(flags, fl)
		if fl&0x08 != 0 { // repeat
			if at >= len(d) {
				return glyph{}, errShort
			}
			for range int(d[at]) {
				flags = append(flags, fl)
			}
			at++
		}
	}
	if len(flags) != points {
		return glyph{}, fmt.Errorf("the glyph for %q has %d flags for %d points", r, len(flags), points)
	}
	xs, at, err := coords(d, at, flags, 0x02, 0x10)
	if err != nil {
		return glyph{}, err
	}
	ys, _, err := coords(d, at, flags, 0x04, 0x20)
	if err != nil {
		return glyph{}, err
	}
	first := 0
	for _, last := range ends {
		if last < first || last >= points {
			return glyph{}, fmt.Errorf("the glyph for %q has a malformed contour", r)
		}
		var c []point
		for i := first; i <= last; i++ {
			if flags[i]&0x01 == 0 {
				return glyph{}, fmt.Errorf("the glyph for %q has a curve; a pixel font draws straight edges", r)
			}
			c = append(c, point{xs[i], ys[i]})
		}
		g.contours = append(g.contours, c)
		first = last + 1
	}
	return g, nil
}

// coords reads one axis of a simple glyph's points, which are stored as deltas.
func coords(d []byte, at int, flags []byte, short, same byte) ([]int, int, error) {
	out := make([]int, len(flags))
	v := 0
	for i, fl := range flags {
		switch {
		case fl&short != 0:
			if at >= len(d) {
				return nil, 0, errShort
			}
			if fl&same != 0 {
				v += int(d[at])
			} else {
				v -= int(d[at])
			}
			at++
		case fl&same == 0:
			delta, err := i16(d, at)
			if err != nil {
				return nil, 0, err
			}
			v += delta
			at += 2
		}
		out[i] = v
	}
	return out, at, nil
}

// bitmap samples r's outline at the centre of each grid square in its bounding box.
func (f *pixelFont) bitmap(r rune) (bitmap, error) {
	if b, ok := f.cache[r]; ok {
		return b, nil
	}
	g, err := f.glyph(r)
	if err != nil {
		return bitmap{}, err
	}
	b := bitmap{
		w:   int(math.Round(float64(g.xMax-g.xMin) / gridPitch)),
		top: int(math.Round((float64(g.yMax)-gridBaseline)/gridPitch)) - 1,
	}
	bottom := int(math.Round((float64(g.yMin) - gridBaseline) / gridPitch))
	b.h = b.top - bottom + 1
	if b.w <= 0 || b.h <= 0 {
		return bitmap{}, fmt.Errorf("the glyph for %q is smaller than a pixel", r)
	}
	b.ink = make([]bool, b.w*b.h)
	for y := range b.h {
		sy := gridBaseline + (float64(b.top-y)+0.5)*gridPitch
		for x := range b.w {
			sx := float64(g.xMin) + (float64(x)+0.5)*gridPitch
			b.ink[y*b.w+x] = winding(g.contours, sx, sy) != 0
		}
	}
	f.cache[r] = b
	return b, nil
}

// winding is the outline's non-zero winding number at (x, y): a ray to the right counts each edge
// it crosses, up as +1 and down as -1.
func winding(contours [][]point, x, y float64) int {
	w := 0
	for _, c := range contours {
		for i, p := range c {
			q := c[(i+1)%len(c)]
			y0, y1 := float64(p.y), float64(q.y)
			if (y0 <= y && y < y1) || (y1 <= y && y < y0) {
				xi := float64(p.x) + (y-y0)*float64(q.x-p.x)/(y1-y0)
				if xi > x {
					if y1 > y0 {
						w++
					} else {
						w--
					}
				}
			}
		}
	}
	return w
}
