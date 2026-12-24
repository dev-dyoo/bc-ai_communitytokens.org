package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// iconManifest is the icon library's list, compiled in and served beside the icons.
const iconManifest = "img/icons/icons.json"

// icon is one entry of the manifest. Its paths are the site's own, as a page names them.
type icon struct {
	ID           string `json:"id"`
	Group        string `json:"group"`
	Alt          string `json:"alt"`
	Source       string `json:"source"`
	Master       string `json:"master"`
	PromptSHA256 string `json:"prompt_sha256"`
}

var (
	// badgeIcons are the icons the badges draw (docs/design/2026-12-11-badges-design.md): the first
	// seven, then the eleven drawn by hand on the lines of April's sheets, then the performance three.
	badgeIcons = []string{"gpu-chip", "laurel", "gpu-card", "server-stack", "globe", "tools", "eow-logo",
		"robot", "picture", "film-frame", "sound-wave", "transcript", "lightning-bolt", "gpu-trio", "memory-module",
		"seedling", "linked-computers", "people-star", "speed-gauge", "shield-check", "heartbeat-monitor"}
	// iconGroups are the design's groups for the library.
	iconGroups = map[string]bool{"mascots": true, "compute": true, "servers": true, "network": true, "contribution": true,
		"status": true, "people": true, "data": true, "tools": true, "marks": true}
	iconID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// iconGrounds are the style.css colours a master is set on: the page grounds (white, grey,
	// cobalt, navy, night) and the badge faces (cobalt, black, purple, teal). Gold draws a badge's
	// frame and no face. A master shows on each as drawn, with no recolouring by the composer.
	iconGrounds = []string{"white", "grey", "cobalt", "navy", "night", "black", "purple", "teal"}
)

// A master shows on a ground when at least iconShows of its opaque pixels reach 3:1 against it,
// the WCAG 2.2 minimum for graphical objects (1.4.11). An outline counts on light grounds and
// the fill on dark ones, so a master drawn in one dark colour vanishes on the dark themes.
const iconShows = 0.1

// loadIcons reads the manifest from the compiled-in files; ok is false when it is absent.
func loadIcons(t *testing.T) (icons []icon, ok bool) {
	t.Helper()
	body, err := fs.ReadFile(files, iconManifest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&icons); err != nil {
		t.Fatalf("%s: %v", iconManifest, err)
	}
	return icons, true
}

// iconFiles are the compiled-in names the manifest lists: itself, and each icon's master, source
// and the source's WebP.
func iconFiles(t *testing.T) []string {
	t.Helper()
	icons, ok := loadIcons(t)
	if !ok {
		return nil
	}
	names := []string{iconManifest}
	for _, ic := range icons {
		src := strings.TrimPrefix(ic.Source, "/")
		names = append(names, strings.TrimPrefix(ic.Master, "/"), src, strings.TrimSuffix(src, ".png")+".webp")
		if ic.Group == marksGroup {
			names = append(names, markSmall(ic)+".png", markSmall(ic)+".webp")
		}
	}
	return names
}

// marksGroup is the group whose tiles show the large source at full size, 96 CSS pixels, in place
// of the 24-pixel master. Its source is 192 pixels, twice the tile, and a 96-pixel copy sits beside
// it as <id>-96.png and .webp.
const marksGroup = "marks"

// markSmall is the compiled-in name, with no extension, of a mark's 96-pixel copy.
func markSmall(ic icon) string {
	return "img/icons/" + ic.ID + "-96"
}

// maxMarkBytes caps each file of a mark's pictures.
const maxMarkBytes = 200 * 1024

// checkMark: a mark's source is 192 pixels square, its small copy 96, each as PNG and WebP, none
// over maxMarkBytes.
func checkMark(t *testing.T, ic icon) {
	t.Helper()
	for _, c := range []struct {
		base string
		side int
	}{{strings.TrimSuffix(strings.TrimPrefix(ic.Source, "/"), ".png"), 192}, {markSmall(ic), 96}} {
		for _, ext := range []string{".png", ".webp"} {
			body, err := fs.ReadFile(files, c.base+ext)
			if err != nil {
				t.Errorf("%s: %s%s is not compiled in", ic.ID, c.base, ext)
				continue
			}
			if len(body) > maxMarkBytes {
				t.Errorf("%s: %s%s is %d bytes, over %d", ic.ID, c.base, ext, len(body), maxMarkBytes)
			}
			if ext == ".png" {
				if cfg, err := png.DecodeConfig(bytes.NewReader(body)); err != nil || cfg.Width != c.side || cfg.Height != c.side {
					t.Errorf("%s: %s%s is %d×%d (%v), want %d×%d", ic.ID, c.base, ext, cfg.Width, cfg.Height, err, c.side, c.side)
				}
			}
		}
	}
}

// rootColours maps each colour style.css names in :root to its hex, "#" and six digits.
func rootColours(t *testing.T) map[string]string {
	t.Helper()
	root := regexp.MustCompile(`(?s):root\s*\{(.*?)\}`).FindStringSubmatch(read(t, "style.css"))
	if root == nil {
		t.Fatal("style.css has no :root block")
	}
	colours := map[string]string{}
	for _, m := range regexp.MustCompile(`--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\s*;`).FindAllStringSubmatch(root[1], -1) {
		colours[m[1]] = strings.ToLower(m[2])
	}
	return colours
}

// sitePalette is the set of colours style.css names in :root.
func sitePalette(t *testing.T, colours map[string]string) map[[3]uint8]bool {
	t.Helper()
	palette := map[[3]uint8]bool{}
	for _, c := range colours {
		b, err := hex.DecodeString(strings.TrimPrefix(c, "#"))
		if err != nil {
			t.Fatal(err)
		}
		palette[[3]uint8{b[0], b[1], b[2]}] = true
	}
	if len(palette) < 8 {
		t.Fatalf("style.css :root names %d colours", len(palette))
	}
	return palette
}

// groundFaults names each of iconGrounds a master all but vanishes on: fewer than iconShows of
// its opaque pixels reach 3:1 against it. colours maps the grounds' names to their hex.
func groundFaults(m *image.NRGBA, colours map[string]string) []string {
	var faults []string
	for _, g := range iconGrounds {
		opaque, shows := 0, 0
		for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y++ {
			for x := m.Rect.Min.X; x < m.Rect.Max.X; x++ {
				c := m.NRGBAAt(x, y)
				if c.A != 255 {
					continue
				}
				opaque++
				if contrast("#"+hex.EncodeToString([]byte{c.R, c.G, c.B}), colours[g]) >= 3 {
					shows++
				}
			}
		}
		if float64(shows) < iconShows*float64(opaque) {
			faults = append(faults, fmt.Sprintf("--%s (%d of %d opaque pixels at 3:1)", g, shows, opaque))
		}
	}
	return faults
}

// iconPrompts maps each icon tools/art/gen_icons.py drew to the SHA-256 of the prompt it sent:
// the icon's subject, a space, then the shared style.
func iconPrompts(t *testing.T) map[string]string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "tools", "art", "prompts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Style string `json:"style"`
		Icons []struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("tools/art/prompts.json: %v", err)
	}
	sums := map[string]string{}
	for _, ic := range p.Icons {
		if ic.Subject != "" {
			sum := sha256.Sum256([]byte(ic.Subject + " " + p.Style))
			sums[ic.ID] = hex.EncodeToString(sum[:])
		}
	}
	return sums
}

// suppliedArt is the prompt_sha256 of an icon cut from supplied art, which no prompt drew.
const suppliedArt = "supplied"

// suppliedBy maps each icon tools/art/prompts.json marks "supplied" to the script that makes it.
func suppliedBy(t *testing.T) map[string]string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "tools", "art", "prompts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Icons []struct {
			ID       string `json:"id"`
			Supplied string `json:"supplied"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("tools/art/prompts.json: %v", err)
	}
	scripts := map[string]string{}
	for _, ic := range p.Icons {
		if ic.Supplied != "" {
			scripts[ic.ID] = ic.Supplied
		}
	}
	return scripts
}

// handDrawn is the prompt_sha256 of an icon drawn by hand, pixel by pixel, which no model drew.
const handDrawn = "hand-drawn"

// handScale is how much larger than its master a hand-drawn icon's source is.
const handScale = 8

// handCredit maps each icon tools/art/prompts.json marks "hand" to the design it follows.
func handCredit(t *testing.T) map[string]string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "tools", "art", "prompts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Icons []struct {
			ID   string `json:"id"`
			Hand string `json:"hand"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("tools/art/prompts.json: %v", err)
	}
	credits := map[string]string{}
	for _, ic := range p.Icons {
		if ic.Hand != "" {
			credits[ic.ID] = ic.Hand
		}
	}
	return credits
}

// checkHand: a hand-drawn icon names the design of April's it follows, and its source is its master
// enlarged handScale times, each pixel a square.
func checkHand(t *testing.T, ic icon) {
	t.Helper()
	if c := handCredit(t)[ic.ID]; !strings.HasPrefix(c, "April's ") {
		t.Errorf("%s: drawn by hand after %q; tools/art/prompts.json names the design of April's it follows", ic.ID, c)
	}
	var pics [2]image.Image
	for i, name := range []string{ic.Master, ic.Source} {
		body, err := fs.ReadFile(files, strings.TrimPrefix(name, "/"))
		if err != nil {
			t.Errorf("%s: %v", ic.ID, err)
			return
		}
		if pics[i], err = png.Decode(bytes.NewReader(body)); err != nil {
			t.Errorf("%s: %s: %v", ic.ID, name, err)
			return
		}
	}
	if pics[1].Bounds() != image.Rect(0, 0, 24*handScale, 24*handScale) {
		t.Errorf("%s: source is %v, want the master at %d times its size", ic.ID, pics[1].Bounds(), handScale)
		return
	}
	for y := range 24 * handScale {
		for x := range 24 * handScale {
			if color.NRGBAModel.Convert(pics[1].At(x, y)) != color.NRGBAModel.Convert(pics[0].At(x/handScale, y/handScale)) {
				t.Errorf("%s: source pixel (%d,%d) differs from the master's", ic.ID, x, y)
				return
			}
		}
	}
}

// banned holds the names the site never carries, put together at run time so that no file in the
// repository spells them: the first two are the pattern for each, the third a form that pattern
// must catch.
var banned = [3]string{"sig" + "il", `pol` + `ar\s*gr` + `id`, "Pol" + "ar" + "Grid"}

// altFaults lists what the house rules find in alt text beyond the rules for every page: an
// opening Nothing, No or Never, an "X, not Y" contrast, a name the site never carries, and words
// that repeat what the image role already says.
func altFaults(alt string) []string {
	var faults []string
	for _, re := range regexps(`^(Nothing|No|Never)\b`, `,\s*not\b`, `(?i)`+banned[0], `(?i)`+banned[1], `(?i)taito`,
		`(?i)microsoft`, `(?i)^(an? |the )?(image|picture|icon|graphic) of\b`) {
		if m := re.FindString(alt); m != "" {
			faults = append(faults, strconv.Quote(m))
		}
	}
	return faults
}

// TestIconManifest: every icon the badges draw is in img/icons/icons.json; each entry's files are
// compiled in; each master is a 24×24 8-bit RGBA PNG whose pixels are clear or opaque in a colour
// style.css names; each source is a square PNG with its WebP beside it; each alt text keeps the
// house rules; each drawn source carries the hash of the prompt that drew it; and every file in
// web/img/icons/ is in the manifest.
func TestIconManifest(t *testing.T) {
	icons, ok := loadIcons(t)
	if !ok {
		t.Fatalf("%s is not compiled in", iconManifest)
	}
	colours := rootColours(t)
	for _, g := range iconGrounds {
		if colours[g] == "" {
			t.Fatalf("style.css :root names no --%s, a ground the icons are set on", g)
		}
	}
	palette, prompts := sitePalette(t, colours), iconPrompts(t)
	seen := map[string]bool{}
	for _, ic := range icons {
		if !iconID.MatchString(ic.ID) || seen[ic.ID] {
			t.Errorf("icon id %q is malformed or repeated", ic.ID)
		}
		seen[ic.ID] = true
		if !iconGroups[ic.Group] {
			t.Errorf("%s: group %q is outside the design's groups", ic.ID, ic.Group)
		}
		if strings.TrimSpace(ic.Alt) == "" {
			t.Errorf("%s: no alt text", ic.ID)
		}
		for _, fault := range slices.Concat(fileFaults(ic.Alt), readerFaults(ic.Alt), altFaults(ic.Alt)) {
			t.Errorf("%s: alt text has %s", ic.ID, fault)
		}
		if want := "/img/icons/" + ic.ID + "-24.png"; ic.Master != want {
			t.Errorf("%s: master %q, want %q", ic.ID, ic.Master, want)
		} else {
			checkMaster(t, ic.ID, strings.TrimPrefix(ic.Master, "/"), palette, colours)
		}
		drawn := strings.HasPrefix(ic.Source, "/img/icons/")
		switch {
		case drawn && ic.Source != "/img/icons/"+ic.ID+".png":
			t.Errorf("%s: source %q, want /img/icons/%s.png", ic.ID, ic.Source, ic.ID)
		case !strings.HasPrefix(ic.Source, "/img/") || path.Ext(ic.Source) != ".png":
			t.Errorf("%s: source %q is not a PNG of the site", ic.ID, ic.Source)
		default:
			checkSource(t, ic.ID, strings.TrimPrefix(ic.Source, "/"))
		}
		if ic.Group == marksGroup {
			checkMark(t, ic)
		}
		switch want, ok := prompts[ic.ID]; {
		case ic.PromptSHA256 == suppliedArt:
			// Cut from supplied art by the script prompts.json names: no prompt drew it.
			if ok || !drawn {
				t.Errorf("%s: marked %q, but a prompt drew it or its source is outside /img/icons/", ic.ID, suppliedArt)
			}
			if script := suppliedBy(t)[ic.ID]; script == "" {
				t.Errorf("%s: marked %q, but tools/art/prompts.json names no script that makes it", ic.ID, suppliedArt)
			} else if _, err := os.Stat(filepath.Join("..", script)); err != nil {
				t.Errorf("%s: %v", ic.ID, err)
			}
		case ic.PromptSHA256 == handDrawn:
			if ok || !drawn {
				t.Errorf("%s: marked %q, but a prompt drew it or its source is outside /img/icons/", ic.ID, handDrawn)
			}
			checkHand(t, ic)
		case drawn && !ok:
			t.Errorf("%s: drawn for the library, but tools/art/prompts.json has no prompt for it", ic.ID)
		case drawn && ic.PromptSHA256 != want:
			t.Errorf("%s: prompt_sha256 %q, want %q from tools/art/prompts.json", ic.ID, ic.PromptSHA256, want)
		case !drawn && ic.PromptSHA256 != "":
			t.Errorf("%s: prompt_sha256 is %q; the source is a site image no prompt drew, so it is empty", ic.ID, ic.PromptSHA256)
		}
	}
	for _, id := range badgeIcons {
		if !seen[id] {
			t.Errorf("the badges draw %s, which the manifest lacks", id)
		}
	}
	listed := map[string]bool{}
	for _, name := range iconFiles(t) {
		listed[name] = true
		if _, err := fs.Stat(files, name); err != nil {
			t.Errorf("the manifest lists %s, which is not compiled in", name)
		}
	}
	err := filepath.WalkDir(filepath.Join("img", "icons"), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if name = filepath.ToSlash(name); !listed[name] {
			t.Errorf("%s is in web/img/icons but not in the manifest", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// checkMaster: name is an 8-bit RGBA PNG of 24×24 whose pixels are clear or opaque, every opaque
// one in the palette, with at least one opaque, and it shows on every one of iconGrounds.
func checkMaster(t *testing.T, id, name string, palette map[[3]uint8]bool, colours map[string]string) {
	t.Helper()
	body, err := fs.ReadFile(files, name)
	if err != nil {
		t.Errorf("%s: master %s is not compiled in", id, name)
		return
	}
	// IHDR follows the 8-byte signature and its own length and type: bit depth at 24, colour type at 25.
	if len(body) < 26 || !bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")) || string(body[12:16]) != "IHDR" ||
		body[24] != 8 || body[25] != 6 {
		t.Errorf("%s: master %s is not an 8-bit RGBA PNG", id, name)
		return
	}
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Errorf("%s: master %s: %v", id, name, err)
		return
	}
	m, ok := img.(*image.NRGBA)
	if !ok || m.Bounds() != image.Rect(0, 0, 24, 24) {
		t.Errorf("%s: master %s is %v, want 24×24", id, name, img.Bounds())
		return
	}
	opaque, strays, partial := 0, 0, 0
	for y := range 24 {
		for x := range 24 {
			c := m.NRGBAAt(x, y)
			switch {
			case c.A == 0:
			case c.A != 255:
				partial++
			case !palette[[3]uint8{c.R, c.G, c.B}]:
				strays++
				opaque++
			default:
				opaque++
			}
		}
	}
	if opaque == 0 {
		t.Errorf("%s: master %s is empty", id, name)
	}
	if partial > 0 {
		t.Errorf("%s: master %s has %d half-clear pixels; a master's pixels are clear or opaque", id, name, partial)
	}
	if strays > 0 {
		t.Errorf("%s: master %s has %d pixels in colours style.css does not name", id, name, strays)
	}
	for _, fault := range groundFaults(m, colours) {
		t.Errorf("%s: master %s all but vanishes on %s; want %.0f%% or more", id, name, fault, 100*iconShows)
	}
}

// checkSource: name is a square PNG of 128 to 512 pixels, and a WebP sits beside it.
func checkSource(t *testing.T, id, name string) {
	t.Helper()
	body, err := fs.ReadFile(files, name)
	if err != nil {
		t.Errorf("%s: source %s is not compiled in", id, name)
		return
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width != cfg.Height || cfg.Width < 128 || cfg.Width > 512 {
		t.Errorf("%s: source %s is %d×%d (%v), want a square of 128 to 512", id, name, cfg.Width, cfg.Height, err)
	}
	webp := strings.TrimSuffix(name, ".png") + ".webp"
	w, err := fs.ReadFile(files, webp)
	if err != nil || len(w) < 12 || string(w[:4]) != "RIFF" || string(w[8:12]) != "WEBP" {
		t.Errorf("%s: %s is missing or not a WebP", id, webp)
	}
}

// TestGroundFaults: a master in black alone vanishes on the dark grounds, one in white alone on
// the light ones, and white inside a black outline shows on every ground.
func TestGroundFaults(t *testing.T) {
	colours := rootColours(t)
	black, white := color.NRGBA{A: 255}, color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	// square is a 24×24 master: clear, with a 10×10 fill inside a one-pixel outline.
	square := func(fill, outline color.NRGBA) *image.NRGBA {
		m := image.NewNRGBA(image.Rect(0, 0, 24, 24))
		for y := 7; y < 17; y++ {
			for x := 7; x < 17; x++ {
				c := fill
				if x == 7 || x == 16 || y == 7 || y == 16 {
					c = outline
				}
				m.SetNRGBA(x, y, c)
			}
		}
		return m
	}
	for name, c := range map[string]struct {
		m    *image.NRGBA
		want []string
	}{
		"black":            {square(black, black), []string{"--cobalt", "--navy", "--night", "--black", "--purple"}},
		"white":            {square(white, white), []string{"--white", "--grey"}},
		"white in outline": {square(white, black), nil},
	} {
		var got []string
		for _, f := range groundFaults(c.m, colours) {
			got = append(got, strings.Fields(f)[0])
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: vanishes on %q, want %q", name, got, c.want)
		}
	}
}

// TestAltFaults: the alt text rules fire on each fault they name, and pass plain alt text.
func TestAltFaults(t *testing.T) {
	for alt, want := range map[string]int{
		"Pixel globe with a grid of lines":          0,
		"Economy of Wisdom Foundation logo":         0,
		"Pixel globe — blue":                        1,
		"A really big chip":                         1,
		"Never a coin":                              2,
		"A chip, not a card":                        1,
		"The " + banned[0] + ".bot mark":            1,
		"Image of a globe":                          1,
		"A globe in the center, in color":           2,
		"Pixel " + banned[2] + " server in Windows": 2,
		"Pixel invader in the Taito style":          1,
		"Microsoft logo":                            1,
		"No wires on the graphics card here":        1,
	} {
		faults := slices.Concat(fileFaults(alt), readerFaults(alt), altFaults(alt))
		if len(faults) != want {
			t.Errorf("%q: faults %q, want %d", alt, faults, want)
		}
	}
}
