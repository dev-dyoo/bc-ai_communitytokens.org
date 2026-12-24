package main

import (
	"fmt"
	"image"
	"image/color"
)

const stickersManifestPath = "internal/badges/stickers.json"

type sticker struct {
	ID       string   `json:"id"`
	Modality string   `json:"modality"`
	Lines    []string `json:"lines"`
}

// stickerPalette holds the colours the stickers' frame, sprites and labels are drawn in, by letter.
var stickerPalette = map[byte]color.NRGBA{
	'K': {0x00, 0x00, 0x00, 0xff}, // black outline
	'W': {0xff, 0xff, 0xff, 0xff}, // white
	'L': {0xdf, 0xdf, 0xdf, 0xff}, // light grey
	'G': {0xc0, 0xc0, 0xc0, 0xff}, // grey
	'S': {0x80, 0x80, 0x80, 0xff}, // shade
	'D': {0x40, 0x40, 0x40, 0xff}, // dark
	'B': {0x00, 0x33, 0xcc, 0xff}, // cobalt
	'C': {0x00, 0xe5, 0xff, 0xff}, // cyan glint
	'Y': {0xff, 0xee, 0x00, 0xff}, // yellow
	'R': {0xff, 0x22, 0x22, 0xff}, // red
}

// ground is a sticker's background: its light tone at the top gives way to its dark one below, in
// steps of an ordered dither, as on April's sheets.
type ground struct{ light, dark color.NRGBA }

// stickerDesign is one sticker's art: its ground and its 24×24 sprite, a letter of stickerPalette
// to a pixel and "." clear.
type stickerDesign struct {
	ground ground
	sprite []string
}

// stickerDesigns are the four stickers, each redrawn by hand on the lines of a design of April's.
var stickerDesigns = map[string]stickerDesign{
	// Chat Buddy, a speech bubble with three dots, from April's Text Badge Collection.
	"modality-text": {
		ground: ground{light: color.NRGBA{0x00, 0x6b, 0x3f, 0xff}, dark: color.NRGBA{0x00, 0x45, 0x3a, 0xff}},
		sprite: []string{
			"........................",
			"........................",
			"....KKKKKKKKKKKKKKKK....",
			"..KKWWWWWWWWWWWWWWWWKK..",
			".KWWWWWWWWWWWWWWWWWWWWK.",
			".KWWWWWWWWWWWWWWWWWWWLK.",
			"KWWWWWWWWWWWWWWWWWWWWWLK",
			"KWWWWWWWWWWWWWWWWWWWWWLK",
			"KWWWKKKWWWKKKWWWKKKWWWLK",
			"KWWWKKKWWWKKKWWWKKKWWWLK",
			"KWWWKKKWWWKKKWWWKKKWWWLK",
			"KWWWWWWWWWWWWWWWWWWWWWLK",
			"KWWWWWWWWWWWWWWWWWWWWLLK",
			".KWWWWWWWWWWWWWWWWWWLLK.",
			".KLWWWWWWWWWWWWWWWLLLLK.",
			"..KKLLLLLLLLLLLLLLLLKK..",
			"....KKWWWLKKKKKKKKKK....",
			"....KWWWLK..............",
			"...KWWWLK...............",
			"...KWWLK................",
			"..KWLKK.................",
			"..KKK...................",
			"........................",
			"........................",
		},
	},
	// Pixel Creator, a camera and a spark, from April's Image Badge Collection.
	"modality-images": {
		ground: ground{light: color.NRGBA{0x7a, 0x22, 0xb8, 0xff}, dark: color.NRGBA{0x45, 0x12, 0x86, 0xff}},
		sprite: []string{
			"...................Y....",
			"...................Y....",
			"..................YWY...",
			"......KKKKKKKK..YYWWWYY.",
			".....KGGGGGGGGK...YWY...",
			"..KKKKGWWWWWWGKKKK.Y....",
			".KGGGGGGGGGGGGGGGGKY....",
			"KGWWWWWWWWWWWWWWWWGK....",
			"KGRRGGGGKKKKKKGGGGGK....",
			"KGRRGGKKSSSSSSKKGGGK....",
			"KDDDDKSSKKKKKKSSKDDK....",
			"KDDDDKSKBBBBBBKSKDDK....",
			"KDDDKSKBCCCBBBBKSKDK....",
			"KDDDKSKBCWWCBBBKSKDK....",
			"KDDDKSKBCWCBBBBKSKDK....",
			"KDDDKSKBBCBBBCBKSKDK....",
			"KDDDDKSKBBBBCBKSKDDK....",
			"KDDDDKSSKKKKKKSSKDDK....",
			"KGGGGGKKSSSSSSKKGGGK....",
			"KSSSSSSSKKKKKKSSSSSK....",
			".KKKKKKKKKKKKKKKKKK.....",
			"........................",
			"........................",
			"........................",
		},
	},
	// Sound Crafter, a pair of headphones, from April's Audio Badge Collection.
	"modality-audio": {
		ground: ground{light: color.NRGBA{0x00, 0x62, 0xa8, 0xff}, dark: color.NRGBA{0x00, 0x33, 0x80, 0xff}},
		sprite: []string{
			"........................",
			".......KKKKKKKKKK.......",
			".....KKWWWWWWWWWWKK.....",
			"....KWWWGGGGGGGGWWWK....",
			"...KWWGKKKKKKKKKKGWWK...",
			"..KWWGK..........KGWWK..",
			"..KWGK............KGWK..",
			".KWGK..............KGWK.",
			".KWGK..............KGWK.",
			".KWGK..............KGWK.",
			".KWGK..............KGWK.",
			"KKKKKKK..........KKKKKKK",
			"KBCCBKSK........KSKBCCBK",
			"KBCBBKSK........KSKBBCBK",
			"KBCBBKSK........KSKBBCBK",
			"KBCBBKSK........KSKBBCBK",
			"KBCBBKSK........KSKBBCBK",
			"KBCBBKSK........KSKBBCBK",
			"KBCBBKSK........KSKBBCBK",
			"KBBBBKSK........KSKBBBBK",
			".KKKKKKK........KKKKKKK.",
			"........................",
			"........................",
			"........................",
		},
	},
	// Film Maker, a reel and its film, from April's Video Badge Collection.
	"modality-video": {
		ground: ground{light: color.NRGBA{0xa0, 0x1c, 0x66, 0xff}, dark: color.NRGBA{0x66, 0x0c, 0x4a, 0xff}},
		sprite: []string{
			"........................",
			".......KKKKKK...........",
			".....KKWWKKWWKK.........",
			"...KKWWWKDDKWWWKK.......",
			"..KKWWWWKDDKWWWLKK......",
			"..KWWWWWWKKWWWLLLK......",
			".KWKKWWWWWWWWLLKKLK.....",
			".KKDDKWWWWWWLLKDDKK.....",
			"KWKDDKWWWWWLLLKDDKLK....",
			"KWWKKWWWWWLLLLLKKLLK....",
			"KWWWWWWWWKKLLLLLLLLK....",
			"KWWWWWWWLKKLLLLLLLLK....",
			"KWWKKWWLLLLLLLLKKLLK....",
			"KWKDDKLLLLLLLLKDDKLK....",
			".KKDDKLLLLLLLLKDDKK.....",
			".KWKKLLLLKKLLLLKKLK.....",
			"..KLLLLLKDDKLLLLLK......",
			"..KKLLLLKDDKLKKKKKKKKKKK",
			"...KKLLLLKKLLKWKWWKWWKWK",
			".....KKLLLLLLKBBBBBBBBBK",
			".......KKKKKKKBCCBBCCBBK",
			".............KBBBBBBBBBK",
			".............KWKWWKWWKWK",
			".............KKKKKKKKKKK",
		},
	},
}

// The sticker's frame: cut corners, a black outline, a bevel and a black line inside it, around the
// ground.
const (
	stickerCut   = 5 // pixels cut from each corner along each side
	stickerFrame = 3 // rings of the frame
)

var (
	stickerIconAt = image.Pt(4, 4)
	// stickerColumn is where the label stands, clear of the sprite and of the frame.
	stickerColumn = image.Rect(29, stickerFrame, badgeW-stickerFrame-1, badgeH-stickerFrame)
	// ditherSteps is the order the pixels of a 4×4 square turn dark in (Bayer's matrix).
	ditherSteps = [4][4]int{{0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5}}
)

// ring is how many pixels (x, y) lies inside the sticker's outline: 0 on the outline, and negative
// in a cut corner.
func ring(x, y int) int {
	dx, dy := min(x, badgeW-1-x), min(y, badgeH-1-y)
	return min(dx, dy, dx+dy-stickerCut)
}

// at is the ground's colour at (x, y).
func (g ground) at(x, y int) color.NRGBA {
	depth := (y - stickerFrame) * 16 / (badgeH - 2*stickerFrame)
	if ditherSteps[y%4][x%4] < depth {
		return g.dark
	}
	return g.light
}

// drawSticker draws one modality sticker at 1x: the frame and ground, the sprite at the left, and
// the label in bold white with a black shadow. The labels on April's sheets also slant; at seven
// pixels tall a slant turns C and B into G, so these stand upright.
func (in *inputs) drawSticker(s sticker) (*image.NRGBA, error) {
	design, ok := stickerDesigns[s.ID]
	if !ok {
		return nil, fmt.Errorf("%s: no sticker design defined", s.ID)
	}
	if len(s.Lines) < 1 || len(s.Lines) > 2 {
		return nil, fmt.Errorf("%s: %d lines; a sticker takes one or two", s.ID, len(s.Lines))
	}
	m := image.NewNRGBA(image.Rect(0, 0, badgeW, badgeH))
	for y := range badgeH {
		for x := range badgeW {
			switch r := ring(x, y); {
			case r < 0:
			case r == 0 || r == 2:
				m.SetNRGBA(x, y, stickerPalette['K'])
			case r == 1 && (y == 1 || x == 1 || x+y == stickerCut+1):
				m.SetNRGBA(x, y, stickerPalette['W'])
			case r == 1:
				m.SetNRGBA(x, y, stickerPalette['G'])
			default:
				m.SetNRGBA(x, y, design.ground.at(x, y))
			}
		}
	}
	if err := drawSprite(m, design.sprite); err != nil {
		return nil, fmt.Errorf("%s: %w", s.ID, err)
	}
	for i, text := range s.Lines {
		mask, err := in.setBold(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID, err)
		}
		w := mask.Rect.Dx()
		if w > stickerColumn.Dx() {
			return nil, fmt.Errorf("%s: line %q is %d px wide; column holds %d px", s.ID, text, w, stickerColumn.Dx())
		}
		mask = at(mask, stickerColumn.Min.X+(stickerColumn.Dx()-w)/2, baselines[len(s.Lines)][i])
		ink(m, mask, image.Pt(1, 1), stickerPalette['K'])
		ink(m, mask, image.Pt(0, 0), stickerPalette['W'])
	}
	return m, nil
}

// drawSprite lays a 24×24 sprite on m at stickerIconAt.
func drawSprite(m *image.NRGBA, sprite []string) error {
	if len(sprite) != iconSize {
		return fmt.Errorf("sprite has %d rows, want %d", len(sprite), iconSize)
	}
	for y, row := range sprite {
		if len(row) != iconSize {
			return fmt.Errorf("sprite row %d is %d px wide, want %d", y, len(row), iconSize)
		}
		for x := range iconSize {
			if row[x] == '.' {
				continue
			}
			c, ok := stickerPalette[row[x]]
			if !ok {
				return fmt.Errorf("sprite (%d,%d) uses unknown colour key %q", x, y, row[x])
			}
			m.SetNRGBA(stickerIconAt.X+x, stickerIconAt.Y+y, c)
		}
	}
	return nil
}

// setBold sets a line of text as setLine does with every stroke two pixels wide, the weight of the
// labels on April's sheets, and the letters still a pixel apart.
func (in *inputs) setBold(text string) (*image.Alpha, error) {
	m, err := in.setLineSpaced(text, letterGap+1, nil)
	if err != nil {
		return nil, err
	}
	r := m.Rect
	out := image.NewAlpha(image.Rect(r.Min.X, r.Min.Y, r.Max.X+1, r.Max.Y))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if a := m.AlphaAt(x, y); a.A != 0 {
				out.SetAlpha(x, y, a)
				out.SetAlpha(x+1, y, a)
			}
		}
	}
	return out, nil
}

// ink draws mask on m in colour c, moved by off.
func ink(m *image.NRGBA, mask *image.Alpha, off image.Point, c color.NRGBA) {
	r := mask.Rect
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if mask.AlphaAt(x, y).A != 0 {
				m.SetNRGBA(x+off.X, y+off.Y, c)
			}
		}
	}
}
