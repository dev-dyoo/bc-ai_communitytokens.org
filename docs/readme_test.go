package docs

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	readmeFirstScreen = 600 << 10 // bytes of pictures before the first heading of the README
	readmeFilm        = 4 << 20   // bytes of the one film
)

func readmeText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestReadmePictures: every picture and file that the README names is there, and every picture says what it shows.
func TestReadmePictures(t *testing.T) {
	readme := readmeText(t)
	for _, m := range regexp.MustCompile(`(?:src|srcset|href)="([^"]+)"|\]\(([^)\s]+)\)`).FindAllStringSubmatch(readme, -1) {
		at := m[1] + m[2]
		if strings.Contains(at, "://") || strings.HasPrefix(at, "#") {
			continue
		}
		file, _, _ := strings.Cut(at, "#")
		if _, err := os.Stat(filepath.Join("..", filepath.FromSlash(file))); err != nil {
			t.Errorf("README.md names %s: %v", at, err)
		}
	}
	for _, img := range regexp.MustCompile(`<img [^>]*>`).FindAllString(readme, -1) {
		if !regexp.MustCompile(` alt="[^"]+"`).MatchString(img) {
			t.Errorf("a picture of README.md lacks its words: %s", img)
		}
	}
}

// TestReadmeWeight: the first screen stays light, and the film of the living city is small and has a picture that
// stands still for whoever asks for less motion.
func TestReadmeWeight(t *testing.T) {
	readme := readmeText(t)
	size := func(at string) int64 {
		info, err := os.Stat(filepath.Join("..", filepath.FromSlash(at)))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	first, _, found := strings.Cut(readme, "\n## ")
	if !found {
		t.Fatal("README.md has no heading")
	}
	var sum int64
	for _, m := range regexp.MustCompile(`(?:src|srcset)="([^":]+)"`).FindAllStringSubmatch(first, -1) {
		sum += size(m[1])
	}
	if sum == 0 || sum > readmeFirstScreen {
		t.Errorf("the pictures before the first heading of README.md weigh %d bytes, want some and at most %d", sum, readmeFirstScreen)
	}

	films := regexp.MustCompile(`(?s)<picture>(?:(?:<source [^>]*>)\s*)*<img src="([^"]*film[^"]*)"[^>]*></picture>`).FindAllStringSubmatch(readme, -1)
	if len(films) != 1 {
		t.Fatalf("README.md shows %d films in a <picture>, want 1", len(films))
	}
	if n := size(films[0][1]); n > readmeFilm {
		t.Errorf("%s weighs %d bytes, want at most %d", films[0][1], n, readmeFilm)
	}
	if !regexp.MustCompile(`<source media="\(prefers-reduced-motion: reduce\)" srcset="[^"]+">`).MatchString(films[0][0]) {
		t.Error("the film of README.md has no still picture for whoever asks for less motion")
	}
	if strings.Contains(readme, ".gif") {
		t.Error("README.md names a GIF, which moves for whoever asks for less motion")
	}
}

// TestReadmeShelf: each of our own games and apps on the showcase stands in the README with a picture that opens it.
func TestReadmeShelf(t *testing.T) {
	readme := readmeText(t)
	b, err := os.ReadFile("../web/entries.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct{ Name, Title, Address string }
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("web/entries.json holds no entry")
	}
	for _, e := range entries {
		link := regexp.MustCompile(`(?s)<a href="` + regexp.QuoteMeta(e.Address) + `">(.*?)</a>`).FindStringSubmatch(readme)
		if link == nil || !strings.Contains(link[1], "docs/img/"+e.Name) || !strings.Contains(link[1], `alt="`+html.EscapeString(e.Title)+`:`) {
			t.Errorf("README.md lacks the picture of %s with its words, as a link to %s", e.Title, e.Address)
		}
	}
}

// TestReadmeHelp: the README says how to give a star and leads to the donation page, below the first screen.
func TestReadmeHelp(t *testing.T) {
	first, rest, _ := strings.Cut(readmeText(t), "\n## ")
	for _, want := range []string{
		`<a href="https://github.com/economyofwisdom/communitytokens.org"><img src="docs/img/give-a-star.webp"`,
		`<a href="https://communitytokens.org/donate"><img src="web/img/donate/donate-button-880.webp"`,
		"Press **Star**",
	} {
		if !strings.Contains(rest, want) {
			t.Errorf("README.md lacks %s", want)
		}
		if strings.Contains(first, want) {
			t.Errorf("README.md has %s before its first heading", want)
		}
	}
}
