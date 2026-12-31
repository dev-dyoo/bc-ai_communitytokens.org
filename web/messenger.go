package web

import (
	"bytes"
	"embed"
	"html"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// The Public AI Messenger: its script and stylesheet, the rooms of its assistants and their pictures.
//
//go:embed chat/messenger.js chat/messenger.css chat/img/*.png chat/img/*.webp
var chatFiles embed.FS

//go:embed chat/messenger.html
var messengerSource string

// The messenger fills one screen: a house in which each assistant is at home, and the chat beside it. Its
// script runs ahead of all others, since it takes a key out of the address.
var messenger = standingPage{Frame{
	Path:     "/messenger",
	Title:    "Public AI Messenger",
	Line:     "Chat with a model that runs on a computer a community member shares. Community Tokens, an initiative under the Economy of Wisdom Foundation.",
	Name:     "Messenger",
	Early:    []string{"/api/boxes", "/api/browser-nodes"},
	First:    []string{"/_/messenger.js"},
	Sheets:   []string{"/_/messenger.css"},
	Class:    "messenger",
	Scene:    "city",
	NoStreet: true,
	Typing:   true,
	Tags:     `<meta name="referrer" content="no-referrer">` + "\n",
	Parts: []Part{
		{To: "chat", Name: "Chat", Icon: "/img/icons/transcript-24.png", Window: true},
		{To: "toolbar", Name: "Box and key", Brief: "Box", Icon: "/img/icons/linked-computers-24.png", Class: "to-box"},
		{To: "options-panel", Name: "Options", Icon: "/img/icons/tools-24.png"},
		{To: "about", Name: "About & Info", Brief: "About", Icon: "/img/icons/people-star-24.png"},
	},
}, messengerSource}

// A box's own address serves the messenger at / and its files under /_/, and every other path there is the
// API's. There the page takes the frame's files from /_/ too, asks the site's API for nothing (Early), and its links to
// other pages lead to the site.
var (
	ownFile  = regexp.MustCompile(`(["(]|, )/((?:img|fonts)/|[a-z-]+\.(?:css|js)")`)
	earlyAsk = regexp.MustCompile(`<link rel="preload" href="/api/[^>]*>\n`)
	goOnline = regexp.MustCompile(`<li[^>]*><button type="button" id="way-in">.*?</button></li>`) // an owner is signed in on the site (ADR 0104), whose store this address lacks
	pageLink = regexp.MustCompile(`href="(/(?:"|[^_"]))`)
	named    = regexp.MustCompile(`/_/((?:img|fonts)/[A-Za-z0-9@./-]+|[a-z-]+\.(?:css|js))`)
)

// siteMark stands in the page of a box host for the address of the site, which comes with each request.
const siteMark = "site:"

func underOwn(body []byte) []byte { return ownFile.ReplaceAll(body, []byte("$1/_/$2")) }

// Chat serves the messenger: the page at / (a box host's address) and /messenger (on the site),
// and each other file at /_/<name>, with those of the frame that it names. Every other path is
// 404. The gateway decides which hosts and paths reach it, and gives the page of a box that box's own
// preview (As). Each file carries an ETag, so a reload revalidates without downloading again.
func Chat() http.Handler {
	byPath := map[string]file{}
	err := fs.WalkDir(chatFiles, "chat", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(chatFiles, name)
		if err != nil {
			return err
		}
		byPath["/_/"+strings.TrimPrefix(name, "chat/")] = ownedFile(name, body)
		return nil
	})
	if err != nil {
		panic(err) // the files are compiled in; a failure here is a build error
	}
	page := messenger.page()
	byPath["/messenger"] = newFile(page, types[".html"])
	atBox := pageLink.ReplaceAll(underOwn(earlyAsk.ReplaceAll(page, nil)), []byte(`href="`+siteMark+"$1"))
	atBox = bytes.Replace(atBox, []byte("<body "), []byte("<body data-box "), 1)
	atBox = goOnline.ReplaceAll(atBox, nil)
	byPath["/"] = newFile(atBox, types[".html"])

	// The frame's files that the page and the two sheets name, and visits.js, which the gateway may add.
	frameSheet, err := fs.ReadFile(files, "frame.css")
	if err != nil {
		panic(err) // compiled in, as above
	}
	all := bytes.Join([][]byte{atBox, underOwn(frameSheet), byPath["/_/messenger.css"].body, []byte("/_/visits.js")}, []byte("\n"))
	for _, m := range named.FindAllSubmatch(all, -1) {
		name := string(m[1])
		if _, ok := byPath["/_/"+name]; ok {
			continue
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			panic(err) // the page names a file that the site lacks; TestChatFilesUsed reads every name
		}
		if path.Ext(name) == ".css" {
			body = underOwn(body)
		}
		byPath["/_/"+name] = ownedFile(name, body)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := byPath[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/":
			f.body = bytes.ReplaceAll(f.body, []byte(`href="`+siteMark), []byte(`href="`+html.EscapeString(siteOf(r))))
			f = withPreview(r, f, "/messenger")
		case "/messenger":
			f = withPreview(r, f, "/messenger")
		}
		f.serve(w, r)
	})
}

// ownedFile is a file under /_/: pictures and fonts stay with the browser for a day, and what is text goes
// out packed.
func ownedFile(name string, body []byte) file {
	ext := path.Ext(name)
	f := newFile(body, types[ext])
	switch ext {
	case ".css", ".js":
		return f.pack()
	case ".ttf":
		f = f.pack()
	}
	f.cache = dayCache
	return f
}
