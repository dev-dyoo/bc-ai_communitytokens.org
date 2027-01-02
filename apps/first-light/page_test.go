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
	"reflect"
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

// TestPreviewSquare: some apps cut a shared picture to its middle square. The name and the line stay inside it,
// with 30 pixels to spare on each side.
func TestPreviewSquare(t *testing.T) {
	f, err := os.Open("web/preview.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // the file was only read
	m, _, err := image.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	const left, right = (1200-630)/2 + 30, (1200+630)/2 - 30
	for _, part := range []struct {
		what        string
		top, bottom int
		ink         func(r, g, b uint32) bool
	}{
		{"the name", 0, 230, func(r, g, b uint32) bool { return r > 220 && g > 60 && b < 90 }},
		{"the line", 560, 630, func(r, g, b uint32) bool { return r > 240 && g > 235 && b > 200 }},
	} {
		in, out := 0, 0
		for y := part.top; y < part.bottom; y++ {
			for x := range 1200 {
				r, g, b, _ := m.At(x, y).RGBA()
				if !part.ink(r>>8, g>>8, b>>8) {
					continue
				}
				if x < left || x >= right {
					out++
				} else {
					in++
				}
			}
		}
		if in < 2000 || out > 0 {
			t.Errorf("%s has %d dots inside the square and %d outside, want it all inside", part.what, in, out)
		}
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
	type object = map[string]any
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
	// The address leads to the page: its name and its certificate stand on the site, and "/" is the page.
	site, _ := stack.Resources["Site"].Properties["DistributionConfig"].(object)
	for name, want := range map[string]any{
		"Aliases":           []any{object{"Ref": "Host"}},
		"DefaultRootObject": "index.html",
		"ViewerCertificate": object{"AcmCertificateArn": object{"Ref": "CertificateArn"}, "SslSupportMethod": "sni-only", "MinimumProtocolVersion": "TLSv1.2_2021"},
		"Enabled":           true,
	} {
		if !reflect.DeepEqual(site[name], want) {
			t.Errorf("the site's %s is %v, want %v", name, site[name], want)
		}
	}
	// The bucket opens to this one site and to reading alone.
	if got, want := stack.Resources["FilesPolicy"].Properties, (object{
		"Bucket": object{"Ref": "Files"},
		"PolicyDocument": object{"Version": "2012-10-17", "Statement": []any{object{
			"Effect": "Allow", "Principal": object{"Service": "cloudfront.amazonaws.com"}, "Action": "s3:GetObject",
			"Resource":  object{"Fn::Sub": "${Files.Arn}/*"},
			"Condition": object{"StringEquals": object{"AWS:SourceArn": object{"Fn::Sub": "arn:aws:cloudfront::${AWS::AccountId}:distribution/${Site}"}}},
		}}},
	}); !reflect.DeepEqual(got, want) {
		t.Errorf("the policy of the bucket is %v, want %v", got, want)
	}
	text := string(raw)
	for _, part := range []string{policy, `"strict-origin-when-cross-origin"`, `"ContentTypeOptions"`, `"AccessControlMaxAgeSec": 31536000`, "camera=()", "TLSv1.2_2021", `"redirect-to-https"`,
		`"BlockPublicAcls": true`, `"BlockPublicPolicy": true`, `"IgnorePublicAcls": true`, `"RestrictPublicBuckets": true`} {
		if !strings.Contains(text, part) {
			t.Errorf("the template lacks %s", part)
		}
	}
}

// standIns are programs that take the place of aws, go and git while deploy.sh runs in a test. aws writes down
// each call and answers as the account would; it reaches no network.
var standIns = map[string]string{
	"go":  `exit 0`,
	"git": `case "$*" in *status*--porcelain*) printf '%s' "${DIRTY}" ;; *) echo "git $* is not expected" >&2; exit 9 ;; esac`,
	"aws": `printf '%s\n' "$*" >>"${CALLS}"
case "$*" in
  *"acm list-certificates"*"--certificate-statuses ISSUED PENDING_VALIDATION"*) echo "${KNOWN}" ;;
  *"acm list-certificates"*) echo arn:old-and-failed ;;
  *"acm request-certificate"*) echo arn:new ;;
  *"Certificate.Status"*) echo ISSUED ;;
  *"describe-stacks"*Files*) echo the-bucket ;;
  *"describe-stacks"*Site*) echo THESITE ;;
esac`,
}

// deploys runs deploy.sh with the stand-ins and returns the calls to aws, what the script said, and its error.
func deploys(t *testing.T, env ...string) (calls []string, said string, err error) {
	t.Helper()
	node(t, "hosting/template.mjs") // skips where Node is missing
	dir := t.TempDir()
	for name, body := range standIns {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil { //nolint:gosec // G306: a stand-in has to be a program
			t.Fatal(err)
		}
	}
	list := filepath.Join(dir, "calls")
	cmd := exec.CommandContext(t.Context(), "bash", "hosting/deploy.sh")
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLS="+list, "KNOWN=None", "DIRTY=")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	got, readErr := os.ReadFile(list) //nolint:gosec // G304: the list lies in the test's own folder
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	return strings.Split(strings.TrimSpace(string(got)), "\n"), string(out), err
}

// TestDeploy: the script brings every file of web/ and the one file, each with its type, and the page last, so
// that a visitor in that minute finds the files the page asks for. The one file is a download.
func TestDeploy(t *testing.T) {
	calls, said, err := deploys(t)
	if err != nil {
		t.Fatalf("deploy.sh: %v\n%s", err, said)
	}
	kinds := map[string]string{".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8",
		".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp"}
	want := []string{"first-light.html"}
	files, err := os.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		want = append(want, f.Name())
	}
	put := regexp.MustCompile(`^s3 cp \S+/up/(\S+) s3://the-bucket/(\S+) --content-type (.+?) --cache-control (.+?)(?: --content-disposition (.+))? --only-show-errors$`)
	var sent []string
	for _, call := range calls {
		m := put.FindStringSubmatch(call)
		if m == nil {
			if strings.HasPrefix(call, "s3") {
				t.Errorf("the script calls aws %s", call)
			}
			continue
		}
		name, attached := m[1], ""
		sent = append(sent, name)
		if name == "first-light.html" {
			attached = `attachment; filename="first-light.html"`
		}
		if m[2] != name || m[3] != kinds[filepath.Ext(name)] || m[5] != attached {
			t.Errorf("%s goes up as %s, type %q, disposition %q; want type %q, disposition %q", name, m[2], m[3], m[5], kinds[filepath.Ext(name)], attached)
		}
	}
	if len(sent) == 0 || sent[len(sent)-1] != "index.html" {
		t.Errorf("the files go up as %q, want index.html last", sent)
	}
	slices.Sort(sent)
	slices.Sort(want)
	if !slices.Equal(sent, want) {
		t.Errorf("the script brings %q, want %q", sent, want)
	}
	all := strings.Join(calls, "\n")
	for _, part := range []string{"cloudformation deploy --stack-name firstlight ", "Host=first-light.app.communitytokens.org", "CertificateArn=arn:new", "create-invalidation --distribution-id THESITE --paths /*"} {
		if !strings.Contains(all, part) {
			t.Errorf("the calls to aws lack %q:\n%s", part, all)
		}
	}
}

// TestDeployCertificate: a certificate that failed or timed out stays in the account's list for days. The script
// asks for the good ones alone, and takes the one it finds.
func TestDeployCertificate(t *testing.T) {
	calls, said, err := deploys(t, "KNOWN=arn:good")
	if all := strings.Join(calls, "\n"); err != nil || !strings.Contains(all, "CertificateArn=arn:good") || strings.Contains(all, "request-certificate") {
		t.Errorf("deploy.sh (%v) does not take the certificate that is there:\n%s\n%s", err, all, said)
	}
}

// TestDeployStops: with changes that no commit holds, the script stops before it calls aws.
func TestDeployStops(t *testing.T) {
	calls, said, err := deploys(t, "DIRTY= M web/first-light.js")
	if err == nil || calls[0] != "" || !strings.Contains(said, "web/first-light.js") {
		t.Errorf("deploy.sh went on with a changed file (%v): %q\n%s", err, calls, said)
	}
	if !strings.Contains(read(t, "hosting/deploy.sh"), "go test") {
		t.Error("deploy.sh leaves out the tests")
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
