// Package firstlight holds the tests of First Light, a page of files only. They read the page as it lies in
// web/, run the two scripts of hosting/ that need no account, and reach no server.
//
//	go test ./apps/first-light/
package firstlight

import (
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	address = "https://first-light.app.communitytokens.org/"
	// policy is the whole of what the page may load: its own scripts, its own styles and its own pictures.
	policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("."), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// node runs a script of this folder and returns what it prints. CI has Node; a computer without it skips.
func node(t *testing.T, script string) []byte {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatal("this test needs node")
		}
		t.Skip("this test needs node")
	}
	cmd := exec.CommandContext(t.Context(), "node", script) //nolint:gosec // G204: the script is one of the two in hosting/, named in this file
	var faults strings.Builder
	cmd.Stderr = &faults
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, faults.String())
	}
	return out
}

// TestNoInline: the policy lets no script and no style run that stands in the page itself.
func TestNoInline(t *testing.T) {
	page := read(t, "web/index.html")
	for what, re := range map[string]string{
		"a style element":             `(?i)<style`,
		"a style attribute":           `(?i)<[^>]+\sstyle\s*=`,
		"an event attribute":          `(?i)<[^>]+\son[a-z]+\s*=`,
		"an address that runs a line": `(?i)javascript:`,
		"a picture in a data address": `(?i)data:image`,
	} {
		if m := regexp.MustCompile(re).FindString(page); m != "" {
			t.Errorf("the page has %s: %q", what, m)
		}
	}
	scripts := regexp.MustCompile(`(?is)<script([^>]*)>(.*?)</script>`).FindAllStringSubmatch(page, -1)
	if len(scripts) != 2 {
		t.Fatalf("%d scripts, want station.js and first-light.js", len(scripts))
	}
	for i, want := range []string{`src="station.js"`, `src="first-light.js"`} {
		if strings.TrimSpace(scripts[i][1]) != want || strings.TrimSpace(scripts[i][2]) != "" {
			t.Errorf("script %d is %q, want %s alone", i, scripts[i][0], want)
		}
	}
	if strings.Contains(read(t, "web/first-light.js"), `setAttribute('style'`) {
		t.Error("the script writes a style attribute, which the policy refuses")
	}
}

// TestAddresses: the page names our own two addresses and loads each thing from beside itself.
func TestAddresses(t *testing.T) {
	known := []string{address, address + "preview.png", "https://communitytokens.org/", "https://communitytokens.org/showcase/first-light"}
	link := regexp.MustCompile(`(?:https?:)?//[a-z0-9-]+\.[^\s"'<>)]+`)
	for _, name := range []string{"index.html", "first-light.css", "first-light.js", "station.js"} {
		for _, at := range link.FindAllString(read(t, "web/"+name), -1) {
			if !slices.Contains(known, at) {
				t.Errorf("%s names %s", name, at)
			}
		}
	}
	page := read(t, "web/index.html")
	for _, m := range regexp.MustCompile(`(?:src|href)="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		if slices.Contains(known, m[1]) || m[1] == "/first-light.html" { // the deploy builds that one
			continue
		}
		if _, err := os.Stat(filepath.Join("web", m[1])); err != nil {
			t.Errorf("the page asks for %s, which web/ lacks", m[1])
		}
	}
	for _, want := range []string{`href="https://communitytokens.org/showcase/first-light"`, `href="/first-light.html" download`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
}

// TestPreview: a shared link shows the picture, and says first what the visitor can do.
func TestPreview(t *testing.T) {
	page := read(t, "web/index.html")
	tags := map[string]string{}
	for _, m := range regexp.MustCompile(`<meta (?:name|property)="([^"]+)" content="([^"]*)">`).FindAllStringSubmatch(page, -1) {
		tags[m[1]] = m[2]
	}
	for name, want := range map[string]string{
		"og:title": "First Light", "og:type": "website", "og:url": address, "og:site_name": "Community Tokens",
		"og:image": address + "preview.png", "og:image:type": "image/png", "og:image:width": "1200", "og:image:height": "630",
		"twitter:card": "summary_large_image",
	} {
		if tags[name] != want {
			t.Errorf("%s is %q, want %q", name, tags[name], want)
		}
	}
	for _, name := range []string{"description", "og:description"} {
		if d := tags[name]; !strings.HasPrefix(d, "Watch ") || len(d) > 160 {
			t.Errorf("%s is %q, want at most 160 letters that begin with Watch", name, d)
		}
	}
	if len(tags["og:image:alt"]) < 40 {
		t.Errorf("og:image:alt is %q, want a sentence", tags["og:image:alt"])
	}
	if !strings.Contains(page, `<link rel="canonical" href="`+address+`">`) || !strings.Contains(page, "<title>First Light</title>") {
		t.Error("the page lacks its title or its canonical address")
	}
	for name, want := range map[string]struct{ w, h, heaviest int }{
		"preview.png": {1200, 630, 300_000}, // above 300 KB WhatsApp leaves the picture out
		"icon.png":    {180, 180, 20_000},
	} {
		f, err := os.Open(filepath.Join("web", name)) //nolint:gosec // G304: the names stand in the table above
		if err != nil {
			t.Error(err)
			continue
		}
		c, kind, err := image.DecodeConfig(f)
		if err != nil || kind != "png" || c.Width != want.w || c.Height != want.h {
			t.Errorf("%s is %s of %dx%d (%v), want png of %dx%d", name, kind, c.Width, c.Height, err, want.w, want.h)
		}
		if s, err := f.Stat(); err != nil || s.Size() > int64(want.heaviest) {
			t.Errorf("%s has %d bytes, want at most %d", name, s.Size(), want.heaviest)
		}
		_ = f.Close()
	}
}

// TestOneFile: the file to download is the whole piece, works from disk without the internet, and has the
// size that the page says.
func TestOneFile(t *testing.T) {
	one := string(node(t, "hosting/one-file.mjs"))
	said := regexp.MustCompile(`Download it \((\d+) KB\)`).FindStringSubmatch(read(t, "web/index.html"))
	if said == nil {
		t.Fatal("the page says no size")
	}
	if got := fmt.Sprint(math.Round(float64(len(one)) / 1000)); got != said[1] {
		t.Errorf("the page says %s KB and the file has %d bytes, which is %s KB", said[1], len(one), got)
	}
	for _, not := range []string{"src=", "stylesheet", "rel=\"icon\"", "preview.png", "/first-light.html", "Download it"} {
		if strings.Contains(one, not) {
			t.Errorf("the file still has %q", not)
		}
	}
	for _, want := range []string{"<style>", "const STATION", "A soft stretch", `default-src 'none'`, "https://communitytokens.org/showcase/first-light"} {
		if !strings.Contains(one, want) {
			t.Errorf("the file lacks %q", want)
		}
	}
	if n := strings.Count(one, "</script>"); n != 2 {
		t.Errorf("%d scripts end in the file, want 2", n)
	}
}

// TestTemplate: the stack is a bucket and a CloudFront site with our policy, and holds no server, table or key.
func TestTemplate(t *testing.T) {
	raw := node(t, "hosting/template.mjs")
	var stack struct {
		Resources map[string]struct {
			Type       string
			Properties map[string]any
		}
		Outputs map[string]any
	}
	if err := json.Unmarshal(raw, &stack); err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, r := range stack.Resources {
		types = append(types, r.Type)
	}
	slices.Sort(types)
	want := []string{"AWS::CloudFront::Distribution", "AWS::CloudFront::OriginAccessControl", "AWS::CloudFront::ResponseHeadersPolicy",
		"AWS::Route53::RecordSet", "AWS::Route53::RecordSet", "AWS::S3::Bucket", "AWS::S3::BucketPolicy"}
	if !slices.Equal(types, want) {
		t.Errorf("the stack makes %q, want %q", types, want)
	}
	for _, out := range []string{"Files", "Site"} {
		if stack.Outputs[out] == nil {
			t.Errorf("deploy.sh reads the output %s, which the stack lacks", out)
		}
	}
	text := string(raw)
	for _, part := range []string{policy, `"strict-origin-when-cross-origin"`, `"ContentTypeOptions"`, `"AccessControlMaxAgeSec": 31536000`, "camera=()", "TLSv1.2_2021", `"redirect-to-https"`, `"BlockPublicPolicy": true`} {
		if !strings.Contains(text, part) {
			t.Errorf("the template lacks %s", part)
		}
	}
}

// TestDeploy: the script is sound, brings every file of web/ and the one file, and serves that one as a download.
func TestDeploy(t *testing.T) {
	if out, err := exec.CommandContext(t.Context(), "bash", "-n", "hosting/deploy.sh").CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	script := read(t, "hosting/deploy.sh")
	files, err := os.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.Contains(script, f.Name()) {
			t.Errorf("deploy.sh leaves out %s", f.Name())
		}
	}
	for _, want := range []string{"first-light.html", "attachment", "go test", "STACK=firstlight", "HOST=first-light.app.communitytokens.org"} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy.sh lacks %q", want)
		}
	}
}

// TestWords: the words on the page are true, and every word here keeps the house rules (web/web_test.go has
// the same lists for the site).
func TestWords(t *testing.T) {
	page := read(t, "web/index.html")
	both := page + read(t, "web/first-light.js")
	for _, want := range []string{
		"One minute, drawn and played live by your device.", "Play with sound", "Play without sound",
		"This piece moves a lot and has one bright sunrise.", "See it as still pictures",
		"By the Economy of Wisdom Foundation.",
		"Inspired by fr-041: debris. by Farbrausch, 2007. None of its pictures, code or music is used here.",
		"The station is a simulation. The quoted words are by an AI model.",
		"This device could not start the 3D picture (WebGL 2).",
		"A soft stretch, like a slow sunrise.", "Tara the Space Red Panda", "inkling-2-mini",
		"Thank you to the computers that answered", "runeweave-ai", "treeislandai", "krugpalace", "wall-e",
		"More at Community Tokens",
	} {
		if !strings.Contains(both, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// Each list is split so that this file passes its own test.
	everywhere := regexp.MustCompile(`(?i)\x{2014}|\b(ju` + `st|rea` + `lly|basic` + `ally|actu` + `ally|sim` + `ply|immut` + `able|ea` + `rn|rew` + `ard|anony` + `mous)\b|space station pix` + `els|world eng` + `ine`)
	readers := regexp.MustCompile(`(?i)\b(cen` + `ter|col` + `or|lic` + `ense|re` + `al|behav` + `ior|priv` + `ate|sec` + `ure)\b`)
	sentence := regexp.MustCompile(`(?m)(?:^|[.!?>] +)(No|Noth` + `ing|Nev` + `er) [a-z]`)
	err := fs.WalkDir(os.DirFS("."), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(name, "art/") || !slices.Contains([]string{".html", ".css", ".js", ".mjs", ".sh", ".md", ".go"}, filepath.Ext(name)) {
			return err
		}
		text := read(t, name)
		if m := everywhere.FindString(text); m != "" {
			t.Errorf("%s says %q", name, m)
		}
		if ext := filepath.Ext(name); ext == ".html" || ext == ".md" {
			words := strings.NewReplacer("../../LICENSE", "", "theme-color", "").Replace(text) // a file's name and a tag's
			for _, re := range []*regexp.Regexp{readers, sentence} {
				if m := re.FindString(words); m != "" {
					t.Errorf("%s says %q", name, m)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
