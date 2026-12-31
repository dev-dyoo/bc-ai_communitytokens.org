package web

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The sizes of the words on the board of a premiere, and the height that the board takes for them. The site's policy
// refuses inline styles, so the page carries numbers and premiere.css holds what each of them stands for.

// premiereBoard are those numbers.
type premiereBoard struct {
	Title int // the size of the title, from 1 for the largest to 5
	By    int // 2 for a maker whose name takes smaller letters on the dark board

	// How high the board is, from 1: on a phone and in a tall window, on the smallest phones, in a wide window, and
	// in a wide one that is low.
	Phone, Small, Wide, Low int
}

// boardLook is one of the two forms of the page, in pixels of the drawing. The words keep 16 pixels of the screen at
// the least, so in a small window they take more of the drawing.
type boardLook struct {
	room         float64    // the width that a line has, less a letter to be safe
	edges        float64    // the height of the board that is no room for words
	title        [5]float64 // the letters of the title by its size, of which the last one keeps the 16 pixels
	by, few      float64    // the letters of the line under it, and those below a title of size 4 or 5
	called       float64    // the letters over the maker's name on the dark board
	maker, small float64    // and those of the name, by its size
	high         []float64  // the heights of the board
}

// These follow premiere.css: a change there is a change here, and TestPremiereBoard compares the two in a browser.
var (
	tallLook = boardLook{room: 308, edges: 37, title: [5]float64{43, 32, 28, 24, 21}, by: 17, few: 16, called: 19, maker: 31, small: 24, high: []float64{126, 142, 160, 178, 196, 214, 232}}
	wideLook = boardLook{room: 895, edges: 41, title: [5]float64{58, 58, 44, 34, 29}, by: 24, few: 20, called: 24, maker: 46, small: 30, high: []float64{132, 158}}
)

const (
	titleRow, byRow, nameRow = 0.94, 1.05, 0.96 // the height of a line for each pixel of its letters
	boardGap                 = 5
)

// Board works out the sizes: the largest title that its length allows and that a wide window holds.
func (p premierePage) Board() premiereBoard {
	b := premiereBoard{Title: premiereStep(p.Title), By: 1}
	if n, _ := measure(p.MadeBy); n > 30 || rowsOf(p.MadeBy, tallLook.maker, tallLook.room) > 2 || rowsOf(p.MadeBy, wideLook.maker, wideLook.room) > 1 {
		b.By = 2
	}
	by := p.Kind.Billed() + " " + p.MadeBy
	need := func(l boardLook, step int, scale float64) float64 {
		least := 16 / scale
		title, under := l.title[step-1], max(l.by, least)
		if step > 3 {
			under = max(l.few, least)
		}
		if step == 5 {
			title = max(title, least)
		}
		called, maker := max(l.called, least), l.maker
		if b.By == 2 {
			maker = max(l.small, least)
		}
		rows := rowsOf(p.Title, title, l.room)
		lit := float64(rows)*title*titleRow + float64(rowsOf(by, under, l.room))*under*byRow
		if rows > 2 || strings.ContainsFunc(p.Title, dotted) {
			lit += 7 // three lines need air, and the dots of a capital stand above its line
		}
		dark := float64(rowsOf(p.Kind.Billed(), called, l.room))*called*byRow + float64(rowsOf(p.MadeBy, maker, l.room))*maker*nameRow
		return l.edges + boardGap + max(lit, dark)
	}
	// The scales are those of a full window and of the lowest one that has this form.
	for b.Title < 5 && max(need(wideLook, b.Title, 1), need(wideLook, b.Title, 0.61)) > wideLook.high[1] {
		b.Title++
	}
	fits := func(l boardLook, from int, scales ...float64) int {
		for _, scale := range scales {
			for from < len(l.high) && need(l, b.Title, scale) > l.high[from-1] {
				from++
			}
		}
		return from
	}
	least := 1
	if b.Title > 3 {
		least = 3 // a long title has room around it
	}
	b.Phone = fits(tallLook, least, 1, 0.92)
	b.Small = fits(tallLook, b.Phone, 0.82)
	b.Wide = fits(wideLook, 1, 1)
	b.Low = fits(wideLook, b.Wide, 0.75, 0.61)
	return b
}

// premiereStep sizes a title by its length and by its longest word, which may have to fit on one line.
func premiereStep(title string) int {
	n, word := measure(title)
	for i, most := range [][2]int{{12, 12}, {24, 14}, {32, 17}, {48, 21}} {
		if n <= most[0] && word <= most[1] {
			return i + 1
		}
	}
	return 5
}

// measure is how many letters wide s is, and its longest word. A Chinese, Japanese or Korean letter is as wide as
// two of ours, and a line may end after any of the first two kinds.
func measure(s string) (all, word int) {
	now := 0
	for _, r := range s {
		w := 1
		switch {
		case breaksAnywhere(r):
			w, now = 2, 0
		case unicode.Is(unicode.Hangul, r):
			w = 2
		case unicode.IsSpace(r):
			now = 0
			all++
			continue
		case unicode.In(r, unicode.M, unicode.Cf), !utf8.ValidRune(r):
			continue
		}
		all += w
		now += w
		word = max(word, now)
	}
	return all, word
}

func breaksAnywhere(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

// rowsOf is how many lines s takes in letters of so many pixels, with room for each line. It counts a line too many
// where it cannot tell.
func rowsOf(s string, size, room float64) int {
	rows, at := 1, 0.0
	for _, word := range strings.Fields(s) {
		whole := 0.0
		for _, r := range word {
			whole += advance(r) * size
		}
		gap := 0.0
		if at > 0 {
			gap = advance(' ') * size
		}
		if at+gap+whole <= room {
			at += gap + whole
			continue
		}
		if at > 0 && !strings.ContainsFunc(word, breaksAnywhere) {
			rows, at, gap = rows+1, 0, 0
		}
		at += gap
		for _, r := range word { // a word wider than a line goes on in the next one
			if w := advance(r) * size; at+w > room {
				rows, at = rows+1, w
			} else {
				at += w
			}
		}
	}
	return rows
}

// dotted says that r is a capital with a mark above it, such as Ё or É.
func dotted(r rune) bool {
	return strings.ContainsRune("ЁЙЇЎ", r) || unicode.IsUpper(r) && (r >= 0xc0 && r < 0x370 || r > 0x37f && r < 0x391)
}

// advance is how wide a letter is in the pixel font, for each pixel of its size. A script that the font lacks stands
// in one of the visitor's fonts, whose letters are wider.
func advance(r rune) float64 {
	switch {
	case unicode.In(r, unicode.M, unicode.Cf):
		return 0
	case unicode.IsSpace(r):
		return 0.2
	case strings.ContainsRune("!.,:;'‘’|il·іιίìíîï", r):
		return 0.3
	case strings.ContainsRune("1I()[]-–Ι", r):
		return 0.42
	case strings.ContainsRune("mwMWжщЩмМшШыЫμΜωώΣ", r):
		return 0.78
	case strings.ContainsRune("%«»πюЮЖљЉњЊ", r):
		return 0.96
	case strings.ContainsRune("—№æÆœŒ", r), r > 0x2000 && !unicode.IsLetter(r):
		return 1.2
	case strings.ContainsRune("atàáâãäåдлаДЛ#", r):
		return 0.7
	case breaksAnywhere(r), unicode.Is(unicode.Hangul, r):
		return 1
	case strings.ContainsRune("ΔΩΐΰςІОП", r), r > 0x17e && r < 0x384, r > 0x45f:
		return 0.85 // the font has no such letter
	}
	return 0.61
}
