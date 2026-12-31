package preview

import (
	"bytes"
	"image"
	"image/color"
	"strings"

	"golang.org/x/image/draw"
)

// Premiere is what the preview of a premiere shows (ADR 0101): the front of a cinema with the title and the maker
// on its board, and the cover on the stage behind its doors.
type Premiere struct {
	Entry  string // the entry's name of a to z, digits and hyphens
	Title  string // in any script
	Called string // what comes before the maker: "A game by"
	By     string // the maker, in any script
	Cover  []byte // the PNG or JPEG of the dressed cover, 3 by 4
}

// The places in the scene premiere, as tools/art/premiere.py draws it: the lit panel of the board, and the frame
// for the cover.
var (
	boardPanel = image.Rect(41, 71, 1159, 195)
	coverFrame = image.Rect(487, 267, 713, 569)
)

// The words on the board: how far they stay from its edges and from each other, and the pixels in a dot of
// the title, where it is short, and of the line under it. A long line under it has two pixels to a dot.
const (
	boardSide, boardTop = 14, 6
	boardGap            = 10
	titleDot            = 8
	makerDot, makerFew  = 3, 2
	makerHigh           = 48 // two lines of the small letters
)

var (
	titleInk = color.RGBA{0x23, 0x09, 0x2c, 255}
	makerInk = color.RGBA{0xa8, 0x20, 0x3c, 255}
)

// PNG draws the picture. A cover too busy for the weight is drawn in larger dots, as on the picture of a box.
func (p Premiere) PNG() ([]byte, error) {
	cover, _, err := image.Decode(bytes.NewReader(p.Cover))
	if err != nil {
		return nil, err
	}
	for dot := 1; ; dot *= 2 {
		m, err := p.draw(cover, dot)
		if err != nil {
			return nil, err
		}
		out, err := encode(m)
		if err != nil || len(out) <= most || dot == 8 {
			return out, err
		}
	}
}

func (p Premiere) draw(cover image.Image, dot int) (*image.RGBA, error) {
	to, err := scene("premiere")
	if err != nil {
		return nil, err
	}
	few := image.NewRGBA(image.Rect(0, 0, coverFrame.Dx()/dot, coverFrame.Dy()/dot))
	draw.CatmullRom.Scale(few, few.Rect, cover, Shown(cover.Bounds(), coverFrame.Size()), draw.Src, nil)
	draw.NearestNeighbor.Scale(to, coverFrame, few, few.Rect, draw.Src, nil)

	maker, err := p.makerLine()
	if err != nil {
		return nil, err
	}
	letters, err := newLettering()
	if err != nil {
		return nil, err
	}
	letters.heavy = 1
	room := image.Rect(boardPanel.Min.X+boardSide, boardPanel.Min.Y+boardTop, boardPanel.Max.X-boardSide, boardPanel.Max.Y-boardTop)
	var name title
	for size, high := titleDot, room.Dy()-boardGap-maker.H; size >= 3; size-- { // one line alone may be too high
		if name = letters.largest(Name(p.Title, p.Entry), image.Pt(room.Dx(), high), size); name.H <= high {
			break
		}
	}
	name.middle, maker.middle = room.Dx(), room.Dx()
	at := image.Pt(room.Min.X, room.Min.Y+(room.Dy()-name.H-boardGap-maker.H)/2)
	name.flat(to, at, titleInk)
	maker.flat(to, at.Add(image.Pt(0, name.H+boardGap)), makerInk)
	return to, nil
}

// makerLine is the kind and the maker, lettered in one line or two.
func (p Premiere) makerLine() (title, error) {
	letters, err := newLettering()
	if err != nil {
		return title{}, err
	}
	letters.heavy, letters.least = 1, makerFew
	return letters.largest(p.maker(), image.Pt(boardPanel.Dx()-2*boardSide, makerHigh), makerDot), nil
}

// maker is the line under the title. A name that the site's letters cannot write stays off the board, where the
// entry's name of a to z would be no maker's.
func (p Premiere) maker() string {
	if by := words(pixelFont, p.By); by != "" {
		return p.Called + " " + by
	}
	return strings.TrimSuffix(p.Called, " by")
}
