package gateway

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/plugin"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

const (
	maxEntryTitle   = 60
	maxEntryLine    = 140
	maxEntryBy      = 60
	maxEntryMade    = 2000
	maxEntryWith    = 60
	maxEntryAddress = 300
	maxEntryName    = 40
	maxEntryMarks   = 4 // accents and vowel signs on one letter: Hebrew and Thai use up to three

	// hubDomain is where the project's own site and apps stand. An entry never points there,
	// whichever gateway takes it.
	hubDomain = "communitytokens.org"
)

// entryInput is what a maker sends, beside the cover and the tick.
type entryInput struct {
	Kind        string `json:"kind"` // the word of a category (web.Kinds)
	Name        string `json:"name"` // the entry's name in its address; empty makes one from the title
	Title       string `json:"title"`
	Line        string `json:"line"`
	Address     string `json:"address"`
	By          string `json:"by"`
	Made        string `json:"made"`
	CreatedWith string `json:"created_with"` // the tools, programs or materials, in the maker's words
	Pool        bool   `json:"pool"`         // the maker says that it calls community computers
	Paid        bool   `json:"paid"`
	Trailer     string `json:"trailer"` // two more links, for the categories that have them
	Shop        string `json:"shop"`

	Domain string `json:"-"` // the gateway's own domain, set by the gateway
}

var entryNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)

// routeEntryNames are the words that the showcase's own addresses use.
var routeEntryNames = []string{"entries", "mine", "new", "add"}

// cleanEntry checks what a maker sent and returns it as the store keeps it. The text stays as typed,
// HTML included, without its control, direction and invisible characters. An error starts with the
// field it is about and is written for the maker. The gateway never opens the address.
func cleanEntry(in entryInput) (store.ShowcaseEntry, error) {
	kind, ok := web.KindNamed(in.Kind)
	if !ok {
		var words []string
		for _, k := range web.Kinds() {
			words = append(words, k.Word)
		}
		return store.ShowcaseEntry{}, errors.New("kind must be one of these: " + strings.Join(words, ", "))
	}
	e := store.ShowcaseEntry{Kind: in.Kind, Paid: in.Paid, ClaimsPool: in.Pool}
	for _, f := range []struct {
		field, typed string
		limit        int
		to           *string
	}{{"title", in.Title, maxEntryTitle, &e.Title}, {"line", in.Line, maxEntryLine, &e.Line}, {"by", in.By, maxEntryBy, &e.By}} {
		*f.to = cleanEntryLine(f.typed)
		if !strings.ContainsFunc(*f.to, drawsGlyph) {
			return store.ShowcaseEntry{}, fmt.Errorf("%s is required", f.field)
		}
		if n := utf8.RuneCountInString(*f.to); n > f.limit {
			return store.ShowcaseEntry{}, fmt.Errorf("%s must be %d characters or fewer: this one has %d", f.field, f.limit, n)
		}
	}
	e.Made = cleanEntryText(in.Made)
	if n := utf8.RuneCountInString(e.Made); n > maxEntryMade {
		return store.ShowcaseEntry{}, fmt.Errorf("made must be %d characters or fewer: this text has %d", maxEntryMade, n)
	}
	if with := cleanEntryLine(in.CreatedWith); strings.ContainsFunc(with, drawsGlyph) { // the maker may leave it out
		e.CreatedWith = with
	}
	if n := utf8.RuneCountInString(e.CreatedWith); n > maxEntryWith {
		return store.ShowcaseEntry{}, fmt.Errorf("created_with must be %d characters or fewer: this one has %d", maxEntryWith, n)
	}
	if claimsUs(e.Title) {
		return store.ShowcaseEntry{}, errors.New("title must not claim to be Community Tokens or the Economy of Wisdom Foundation")
	}
	if ownEntry(e.Title) {
		return store.ShowcaseEntry{}, errors.New("title belongs to something that is already on the showcase")
	}
	if claimsUs(e.By) {
		return store.ShowcaseEntry{}, errors.New("by must not claim to be Community Tokens or the Economy of Wisdom Foundation")
	}
	var err error
	if e.Address, err = cleanEntryAddress(in.Address, in.Domain); err != nil {
		return store.ShowcaseEntry{}, err
	}
	for _, l := range []struct {
		field, typed string
		has          web.Offer
		to           *string
	}{{"trailer", in.Trailer, kind.Trailer, &e.Trailer}, {"shop", in.Shop, kind.Shop, &e.Shop}} {
		if strings.TrimSpace(l.typed) == "" {
			continue
		}
		if l.has.Label == "" {
			return store.ShowcaseEntry{}, fmt.Errorf("%s is a link that this category has no place for: leave it out", l.field)
		}
		if *l.to, err = cleanEntryLink(l.field, l.typed, in.Domain); err != nil {
			return store.ShowcaseEntry{}, err
		}
	}
	if e.Name, err = cleanEntryName(in.Name, e.Title); err != nil {
		return store.ShowcaseEntry{}, err
	}
	return e, nil
}

// drawsGlyph reports whether r draws something on its own: a letter, a digit, a sign or a picture.
func drawsGlyph(r rune) bool { return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) }

// cleanEntryLine trims a line, makes one space of each run of them, and drops the characters that
// draw nothing: controls, direction marks, the Hangul fillers and the empty Braille cell among them.
// A joiner stays where joins says so. A letter keeps maxEntryMarks marks, since a pile of them draws
// over the lines around it.
func cleanEntryLine(s string) string {
	var out []rune
	space, joiner, marks := false, rune(0), 0
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = len(out) > 0
			continue
		case r == 0x200c, r == 0x200d:
			joiner = r
			continue
		case r == 0x2800, plugin.ForbiddenRune(r), unicode.In(r, unicode.Cc, unicode.Cf):
			continue
		case !unicode.Is(unicode.M, r):
			marks = 0
		case marks == maxEntryMarks:
			continue
		default:
			marks++
		}
		if space {
			out = append(out, ' ')
		} else if joiner != 0 && joins(out, joiner, r) {
			out = append(out, joiner)
		}
		out = append(out, r)
		space, joiner = false, 0
	}
	return string(out)
}

// joins reports whether a joiner between before and next is part of how they are written: U+200D
// between two pictures, as in a family, and either joiner between two letters of a script that has
// a use for it, such as Persian or Sinhala. Marks and skin tones belong to what they follow.
func joins(before []rune, joiner, next rune) bool {
	i := len(before) - 1
	for i >= 0 && (unicode.Is(unicode.M, before[i]) || before[i] >= 0x1f3fb && before[i] <= 0x1f3ff) {
		i--
	}
	if i < 0 {
		return false
	}
	if unicode.Is(unicode.So, before[i]) {
		return joiner == 0x200d && unicode.Is(unicode.So, next)
	}
	letter := func(r rune) bool {
		return unicode.IsLetter(r) && !unicode.In(r, unicode.Latin, unicode.Cyrillic, unicode.Greek)
	}
	return letter(before[i]) && letter(next)
}

// cleanEntryText cleans a text of several lines: each line as cleanEntryLine does, with at most one
// empty line between two others.
func cleanEntryText(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n").Replace(s)
	var b strings.Builder
	gap := false
	for line := range strings.SplitSeq(s, "\n") {
		line = cleanEntryLine(line)
		if line == "" {
			gap = true
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
			if gap {
				b.WriteByte('\n')
			}
		}
		gap = false
		b.WriteString(line)
	}
	return b.String()
}

// cleanEntryAddress checks the address of a maker's own site and returns it with its host in lower case.
func cleanEntryAddress(raw, domain string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("address is required")
	}
	return cleanEntryLink("address", raw, domain)
}

// cleanEntryLink checks a link that stands in field, as cleanEntryAddress has it. A browser follows it, so a
// form that browsers and Go read in two ways is refused. A refusal starts with the field.
func cleanEntryLink(field, raw, domain string) (string, error) {
	raw = strings.TrimSpace(raw)
	refuse := func(why string) (string, error) { return "", errors.New(field + " " + why) }
	tooLong := fmt.Sprintf("must be %d characters or fewer", maxEntryAddress)
	if len(raw) > maxEntryAddress {
		return refuse(tooLong)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune("\\\"<>`", r) }) {
		return refuse("must be in the form a browser copies it: ASCII letters, digits and signs, without spaces")
	}
	u, err := url.Parse(raw)
	if _, bad := errors.AsType[url.EscapeError](err); bad {
		return refuse("has a % that is no part of a code like %20: write it as %25")
	}
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return refuse("must be a full web address that starts with https://")
	}
	if u.User != nil {
		return refuse("must not hold a login")
	}
	host := strings.ToLower(u.Host)
	if strings.Contains(host, ":") {
		return refuse("must use a domain name without a port")
	}
	if !proto.PublicHost(host) {
		return refuse("must use a public domain name in ASCII letters, digits and hyphens: " +
			"a name in another script goes in its ASCII form, which starts with xn--")
	}
	for _, own := range []string{hubDomain, strings.ToLower(domain)} {
		if own != "" && (host == own || strings.HasSuffix(host, "."+own)) {
			if field == "address" {
				return refuse("must be on your own site: this one is on ours")
			}
			return refuse("must be on another site: this one is ours")
		}
	}
	u.Host = host
	out := u.String()
	if len(out) > maxEntryAddress {
		return refuse(tooLong)
	}
	return out, nil
}

// cleanEntryName checks the entry's name in the address, or makes one from the title when the maker
// gave none.
func cleanEntryName(name, title string) (string, error) {
	if name == "" {
		if name = entryNameFrom(title); !entryNameRE.MatchString(name) {
			return "", errors.New("name is required for this title: choose 3 to 40 lowercase letters, digits or hyphens for the entry's address")
		}
	}
	if !entryNameRE.MatchString(name) {
		return "", errors.New("name must be 3 to 40 lowercase letters, digits or hyphens, with a letter or a digit at each end")
	}
	if slices.Contains(routeEntryNames, name) || ownEntry(name) || claimsUs(name) {
		return "", errors.New("name is reserved: choose another")
	}
	return name, nil
}

// entryNameFrom makes a name from a title: its Latin letters without accents and its digits, with
// a hyphen for whatever stands between them, cut after the last word that fits.
func entryNameFrom(title string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range title {
		r = unicode.ToLower(r)
		s := latinBase[r]
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			s = string(r)
		case r == '\'' || r == 0x2019 || unicode.Is(unicode.M, r): // an apostrophe or an accent of its own
			continue
		}
		if s == "" {
			hyphen = b.Len() > 0
			continue
		}
		if hyphen {
			b.WriteByte('-')
			hyphen = false
		}
		b.WriteString(s)
	}
	name := b.String()
	if len(name) <= maxEntryName {
		return name
	}
	if i := strings.LastIndexByte(name[:maxEntryName+1], '-'); i > 0 {
		return name[:i]
	}
	return name[:maxEntryName]
}

// claimsUs reports whether s reads as holding the project's name or the Foundation's.
func claimsUs(s string) bool {
	s = looksOf(s)
	return strings.Contains(s, looksOf("Community Tokens")) || strings.Contains(s, looksOf("Economy of Wisdom"))
}

// ownEntry reports whether s, a title or a name, reads as one of the project's own entries. "and"
// counts as little as "&" does, which looksOf drops.
func ownEntry(s string) bool {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) && lookAlikes[r] == ""
	})
	s = looksOf(strings.Join(slices.DeleteFunc(words, func(w string) bool { return looksOf(w) == looksOf("and") }), " "))
	return slices.ContainsFunc(web.Entries(), func(own web.Entry) bool { return looksOf(own.Name) == s })
}

// looksOf folds s to how it reads at a glance: lower case, without accents, spaces and signs, with
// each look-alike letter or digit as the Latin letter it resembles. I, L and 1 all fold to l, and V
// to u, since some letters pass for either. It serves to compare two texts, and is never shown.
func looksOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if l, ok := latinLook(r); ok || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteString(l)
		}
	}
	return strings.NewReplacer("uu", "w", "rn", "m").Replace(b.String())
}

// latinLook returns the Latin letter or digit that r reads as. When the tables hold none, it returns
// r in lower case and false.
func latinLook(r rune) (string, bool) {
	r = plainLetter(r)
	if l, ok := lookAlikes[r]; ok { // capitals first: a capital can look like another letter than its small form
		return l, true
	}
	r = unicode.ToLower(r)
	if l, ok := lookAlikes[r]; ok {
		return l, true
	}
	if l, ok := latinBase[r]; ok {
		return strings.NewReplacer("i", "l", "v", "u").Replace(l), true
	}
	return string(r), r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}

// strangeLetters reports whether s has a letter that latinLook does not know, which the queue marks
// for Sev: it may read as a Latin one that the checks above did not see. The everyday letters of
// Russian, Ukrainian and Greek are known, and the scripts named here look like no Latin.
func strangeLetters(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		if _, ok := latinLook(r); ok {
			return false
		}
		switch alphabetOf(r) {
		case "", "Han", "Arabic", "Hebrew", "Devanagari", "Thai":
			return false
		case "Cyrillic":
			return r > 0x45f
		case "Greek":
			return r > 0x3ff
		}
		return true
	})
}

// plainLetter returns the ASCII letter or digit behind a styled one: raised, lowered, wide, in a
// circle or a square, or from the mathematical alphabets. Any other rune comes back as it is.
func plainLetter(r rune) rune {
	if l, ok := raised[r]; ok {
		return rune(l[0])
	}
	for _, s := range [...]struct{ first, last, base, cycle rune }{
		{0xff10, 0xff19, '0', 10}, {0xff21, 0xff3a, 'A', 26}, {0xff41, 0xff5a, 'a', 26}, // wide
		{0x249c, 0x24b5, 'a', 26}, {0x24b6, 0x24cf, 'A', 26}, {0x24d0, 0x24e9, 'a', 26}, // in brackets and circles
		{0x1f110, 0x1f129, 'A', 26}, {0x1f130, 0x1f149, 'A', 26}, {0x1f150, 0x1f169, 'A', 26}, {0x1f170, 0x1f189, 'A', 26}, // in squares
		{0x1f1e6, 0x1f1ff, 'A', 26}, // the letters of flags
		{0x1d7ce, 0x1d7ff, '0', 10}, // mathematical digits
	} {
		if r >= s.first && r <= s.last {
			return s.base + (r-s.first)%s.cycle
		}
	}
	if r >= 0x1d400 && r <= 0x1d6a3 { // thirteen mathematical alphabets, each A to Z and a to z
		i := (r - 0x1d400) % 52
		if i >= 26 {
			return 'a' + i - 26
		}
		return 'A' + i
	}
	return r
}

// raised gives the letter or digit behind a superscript, a subscript or a double-struck one.
var raised = letterTable(map[string]string{
	"0": "\u2070\u2080", "1": "\u00b9\u2081", "2": "\u00b2\u2082", "3": "\u00b3\u2083", "4": "\u2074\u2084",
	"5": "\u2075\u2085", "6": "\u2076\u2086", "7": "\u2077\u2087", "8": "\u2078\u2088", "9": "\u2079\u2089",
	"A": "\u1d2c", "B": "\u1d2e\u212c", "C": "\u212d\ua7f2", "D": "\u1d30\u2145", "E": "\u1d31", "F": "\ua7f3", "G": "\u1d33",
	"H": "\u1d34\u210b\u210c\u210d", "I": "\u1d35", "J": "\u1d36", "K": "\u1d37", "L": "\u1d38\u2112", "M": "\u1d39", "N": "\u1d3a",
	"O": "\u1d3c", "P": "\u1d3e\u2119", "Q": "\u211a\ua7f4", "R": "\u1d3f\u211b\u211c\u211d", "T": "\u1d40", "U": "\u1d41",
	"V": "\u2c7d", "W": "\u1d42", "Z": "\u2124\u2128",
	"a": "\u00aa\u1d43\u2090", "b": "\u1d47", "c": "\u1d9c", "d": "\u1d48\u2146", "e": "\u1d49\u2091\u2147", "f": "\u1da0", "g": "\u1d4d",
	"h": "\u02b0\u2095", "i": "\u1d62\u2071\u2148", "j": "\u02b2\u2149\u2c7c", "k": "\u1d4f\u2096", "l": "\u02e1\u2097", "m": "\u1d50\u2098",
	"n": "\u207f\u2099", "o": "\u00ba\u1d52\u2092", "p": "\u1d56\u209a", "q": "\U000107a5", "r": "\u02b3\u1d63", "s": "\u02e2\u209b",
	"t": "\u1d57\u209c", "u": "\u1d58\u1d64", "v": "\u1d5b\u1d65", "w": "\u02b7", "x": "\u02e3\u2093", "y": "\u02b8", "z": "\u1dbb",
})

// latinBase gives the plain letters of a small Latin letter with an accent, a stroke, a hook or a
// ligature.
var latinBase = letterTable(map[string]string{
	"a": "àáâãäåāăąǎǟǡǻȁȃȧᶏḁẚạảấầẩẫậắằẳẵặⱥ", "b": "ƀƃɓᵬᶀḃḅḇꞗ", "c": "çćĉċčƈȼɕḉꞓꞔ", "d": "ďđðƌȡɖɗᵭᶁᶑḋḍḏḑḓꟈ",
	"e": "èéêëēĕėęěẽȅȇȩɇᶒḕḗḙḛḝẹẻếềểễệⱸꬴ", "f": "ᵮᶂḟꞙ", "g": "ĝğġģǥǧǵɠᶃḡꞡ", "h": "ĥħȟɦḣḥḧḩḫẖⱨꞕ",
	"i": "ìíîïĩīĭįıǐȉȋɨᶖḭḯỉị", "j": "ĵǰɉʝ", "k": "ķƙǩᶄḱḳḵⱪꝁꝃꝅꞣ", "l": "ĺļľŀłƚȴɫɬɭᶅḷḹḻḽⱡꝉꞎꬷꬸꬹ", "m": "ɱᵯᶆḿṁṃꬺ",
	"n": "ñńņňŋƞǹȵɲɳᵰᶇṅṇṉṋꞑꞥꬻ", "o": "òóôõöøōŏőǒơǫǭǿȍȏȫȭȯȱṍṏṑṓọỏốồổỗộớờởỡợⱺꝋꝍ", "p": "ƥᵱᵽᶈṕṗꝑꝓꝕ", "q": "ɋʠꝗꝙ",
	"r": "ŕŗřȑȓɍɼɽɾᵲᵳᶉṙṛṝṟꞧꭉ", "s": "śŝşšșſȿʂᵴᶊṡṣṥṧṩẛẜẝꞩꟊ", "t": "ţťŧțƫƭȶʈᵵṫṭṯṱẗⱦ",
	"u": "ùúûüũūŭůűųǔưǖǘǚǜȕȗᶙṳṵṷṹṻụủứừửữựꞹꭎꭒ", "v": "ʋᶌṽṿⱱⱴꝟ", "w": "ŵẁẃẅẇẉẘⱳ", "x": "ᶍẋẍꭖꭗꭘꭙ", "y": "ýÿŷỳƴȳɏẏẙỵỷỹỿꭚ",
	"z": "źżžƶȥɀʐʑᵶᶎẑẓẕⱬ", "ae": "æǣǽ", "oe": "œ", "ss": "ß", "th": "þ", "ff": "ﬀ", "fi": "ﬁ", "fl": "ﬂ", "ffi": "ﬃ", "ffl": "ﬄ",
	"st": "ﬅﬆ",
})

// lookAlikes gives the Latin letter that a letter of another alphabet, a digit or a sign resembles.
// The letters are written as escapes, since on a screen they read as the Latin ones. In each line:
// Cyrillic, then Greek, then the rest, where the small capitals, turned letters and phonetic letters
// of Latin itself are.
var lookAlikes = letterTable(map[string]string{
	"a": "\u0410\u0430" + "\u0391\u03b1" + "\u0251\u0250\u0252\u1d00\u1d90@4",
	"b": "\u0412\u0432\u044c" + "\u0392\u03b2" + "\u0299\u0185\u1d03",
	"c": "\u0421\u0441" + "\u03f9\u03f2" + "\u1d04\u2184\u0297\u217d\u2102\u00a2",
	"d": "\u0500\u0501" + "\u1d05\u1d06\ua77a\u217e",
	"e": "\u0415\u0435\u0404\u0454\u0417\u0437" + "\u0395\u03b5" + "\u01dd\u0258\u0259\u025a\u025b\u025c\u025d\u025e\u029a\u0292\u021d\u1d07\u1d08\u1d93\u1d94\u1d95\u2c7b\uab32\uab33\u212f\u2130\u20ac3",
	"f": "\u03dc\u03dd" + "\u0192\ua730\ua77c\u2131",
	"g": "\u050c\u050d" + "\u0261\u0262\u029b\u1d77\u1d79\u210a",
	"h": "\u041d\u043d\u04ba\u04bb" + "\u0397" + "\u029c\u0265\u0267\u210e",
	"j": "\u0408\u0458" + "\u0237\u025f\u0284\u1d0a",
	"k": "\u041a\u043a" + "\u039a\u03ba" + "\u1d0b\u0138\u029e",
	"l": "iIlL1" + "\u0406\u0456\u0407\u0457\u04c0\u04cf" + "\u0399\u03b9" + "\u026a\u029f\u0269\u01c0\u01c3\u1d09\u1d0c\u1d7b\u1d7c\ua747\ua781\u2110\u2111\u2113\u2139\u2160\u2170\u217c",
	"m": "\u041c\u043c" + "\u039c" + "\u1d0d\u026f\u0270\ua7fa\u217f\u2133",
	"n": "\u0418\u0438\u041f\u043f" + "\u039d\u03b7" + "\u0274\u0149\u1d0e\u0578\u2115",
	"o": "\u041e\u043e\u0472\u0473\u04e8\u04e9" + "\u039f\u03bf\u03c3\u0398\u03b8" + "\u1d0f\u0254\u0275\u0277\u0298\u1d10\u1d11\u1d12\u1d13\uab3d\uab3e\u0555\u0585\u21340",
	"p": "\u0420\u0440" + "\u03a1\u03c1" + "\u1d18\u01bf",
	"q": "\u051a\u051b" + "\ua7af",
	"r": "\u042f\u044f\u0433" + "\u0280\u0279\u027a\u027b\u027f\u0281\u1d19\u1d1a\ua75b\ua783\uab45\uab46\uab47\uab4b\uab4c",
	"s": "\u0405\u0455" + "\ua731\ua785\u01a8\u01bd\u0283\u0286\u054f$5",
	"t": "\u0422\u0442" + "\u03a4\u03c4" + "\u1d1b\u0287\ua7877",
	"u": "uUvV" + "\u0426\u0446\u0474\u0475" + "\u03c5\u03bd" + "\u1d1c\u0289\u028a\u028b\u028c\u1d1d\u1d20\u1d7e\u1d7f\u1efd\uab4f\u054d\u057d\u2174",
	"w": "\u0460\u0461\u051c\u051d\u0428\u0448" + "\u03c9" + "\u1d21\u028d\ua7b7",
	"x": "\u0425\u0445" + "\u03a7\u03c7" + "\u00d7\uab53\u2179",
	"y": "\u0423\u0443\u04ae\u04af" + "\u03a5\u03b3" + "\u028f\u028e\u0263\ua761",
	"z": "\u0396" + "\u1d22\ua763",
})

// letterTable turns a list of letters for each reading into a table by letter.
func letterTable(byReading map[string]string) map[rune]string {
	out := map[rune]string{}
	for reading, letters := range byReading {
		for _, r := range letters {
			out[r] = reading
		}
	}
	return out
}

// mixedAlphabets reports whether the letters of s come from more than one alphabet, which the queue
// marks for Sev. Digits, signs, pictures and accents belong to every alphabet, and the scripts that
// Chinese, Japanese and Korean write side by side count as one.
func mixedAlphabets(s string) bool {
	first := ""
	for _, r := range s {
		script := alphabetOf(r)
		if script == "" {
			continue
		}
		if first == "" {
			first = script
		}
		if script != first {
			return true
		}
	}
	return false
}

// alphabetOf names the script of the letter r, or returns "" for a character that has none.
func alphabetOf(r rune) string {
	if !unicode.IsLetter(r) {
		return ""
	}
	for name, table := range unicode.Scripts {
		if !unicode.Is(table, r) {
			continue
		}
		switch name {
		case "Common", "Inherited":
			return ""
		case "Hiragana", "Katakana", "Bopomofo", "Hangul":
			return "Han"
		}
		return name
	}
	return ""
}
