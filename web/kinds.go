package web

import (
	"slices"
	"strings"
)

// The shelves of the showcase, by the words that its tabs and its addresses (?show=) use.
const (
	shelfGames = "games"
	shelfApps  = "apps"
	shelfBooks = "books"
	shelfMedia = "media"
)

// Offer is one of the two links that a maker may add to the main one: what the form calls it, and what the
// button on the entry's page says. A kind without it has neither.
type Offer struct{ Label, Verb string }

// Kind is a category that a maker chooses, with the words that the form and the pages use for it. Word is the
// one that the store and the API keep.
type Kind struct {
	Word   string
	Choice string // on the form's button: "Book or written work"
	Shelf  string // the tab it stands under
	Object string // what stands on the shelf: box, book, record, tape or frame, each drawn in showcase.css
	Verb   string // on the button that leads to the maker's site
	Called string // before "by Ada" on the entry's page
	Noun   string // in a sentence, after "a new"
	Strip  string // before "community computers" on the lime strip
	Back   string // the heading over how it was made

	// What the form says to a maker of this kind.
	Yours   string // on the empty box, before "here", and on its card
	Title   string
	By      string
	Cover   string
	Line    string
	Made    string
	Where   string // under the link
	Pool    string // beside the tick that asks for the strip
	Trailer Offer
	Shop    Offer
}

// kinds are in the order in which the form gives them.
var kinds = []Kind{
	{
		Word: "game", Choice: "Game", Shelf: shelfGames, Object: "box", Verb: "Play", Called: "Game", Noun: "game",
		Strip: "Play with", Back: "The back of the box",
		Yours: "Your game", Title: "Title", By: "Who made it", Cover: "Picture for the front", Line: "A few words about it", Made: "How it was made",
		Where: "The game stays on your own site, and we link to it.", Pool: "It is played by community computers",
		Trailer: Offer{"Link to a trailer", "Watch the trailer"},
	},
	{
		Word: "app", Choice: "App", Shelf: shelfApps, Object: "box", Verb: "Open", Called: "App", Noun: "app",
		Strip: "Thinks on", Back: "The back of the box",
		Yours: "Your app", Title: "Title", By: "Who made it", Cover: "Picture for the front", Line: "A few words about it", Made: "How it was made",
		Where: "The app stays on your own site, and we link to it.", Pool: "It thinks on community computers",
	},
	{
		Word: "book", Choice: "Book or written work", Shelf: shelfBooks, Object: "book", Verb: "Read", Called: "Book", Noun: "book",
		Strip: "Written with", Back: "The back cover",
		Yours: "Your book", Title: "Title of the book or series", By: "Author", Cover: "Cover", Line: "Short description", Made: "How it was written",
		Where: "Your own website, or a page about the book. The book stays there, and we link to it.", Pool: "Community computers helped to write it",
		Trailer: Offer{"Link to a trailer", "Watch the trailer"}, Shop: Offer{"Link to buy or read it", "Buy or read"},
	},
	{
		Word: "blog", Choice: "Blog or publication", Shelf: shelfBooks, Object: "book", Verb: "Read", Called: "Publication", Noun: "blog or publication",
		Strip: "Written with", Back: "The back cover",
		Yours: "Your pages", Title: "Name of the blog or publication", By: "Author or editor", Cover: "Picture for the front", Line: "Short description", Made: "How it is written",
		Where: "Its own address. Your pages stay there, and we link to them.", Pool: "Community computers help to write it",
	},
	{
		Word: "music", Choice: "Music or audio", Shelf: shelfMedia, Object: "record", Verb: "Listen", Called: "Music", Noun: "piece of music or audio",
		Strip: "Made with", Back: "The back of the sleeve",
		Yours: "Your music", Title: "Title of the song, album or show", By: "Artist", Cover: "Cover", Line: "A few words about it", Made: "How it was made",
		Where: "Your own website, or the page where people listen. The music stays there, and we link to it.", Pool: "Community computers helped to make it",
		Trailer: Offer{"Link to a video", "Watch the video"}, Shop: Offer{"Link to buy or stream it", "Buy or stream"},
	},
	{
		Word: "film", Choice: "Film or video", Shelf: shelfMedia, Object: "tape", Verb: "Watch", Called: "Film", Noun: "film or video",
		Strip: "Made with", Back: "The back of the case",
		Yours: "Your film", Title: "Title of the film or series", By: "Who made it", Cover: "Poster", Line: "A few words about it", Made: "How it was made",
		Where: "Your own website, or the page where people watch. The film stays there, and we link to it.", Pool: "Community computers helped to make it",
		Trailer: Offer{"Link to a trailer", "Watch the trailer"}, Shop: Offer{"Link to buy or rent it", "Buy or rent"},
	},
	{
		Word: "art", Choice: "Digital artwork", Shelf: shelfMedia, Object: "frame", Verb: "Look", Called: "Artwork", Noun: "artwork",
		Strip: "Made with", Back: "Behind the picture",
		Yours: "Your art", Title: "Title of the work or collection", By: "Artist", Cover: "Picture for the frame", Line: "A few words about it", Made: "How it was made",
		Where: "Your own website, or a page with the work. The work stays there, and we link to it.", Pool: "Community computers helped to make it",
		Shop: Offer{"Link to buy it or a print", "Buy it or a print"},
	},
	{
		Word: "interactive", Choice: "Interactive experience", Shelf: shelfMedia, Object: "box", Verb: "Open", Called: "Interactive experience", Noun: "interactive experience",
		Strip: "Thinks on", Back: "More about it",
		Yours: "Your creation", Title: "Title", By: "Who made it", Cover: "Picture for the front", Line: "A few words about it", Made: "How it was made",
		Where: "It stays on your own site, and we link to it.", Pool: "It thinks on community computers",
		Trailer: Offer{"Link to a trailer", "Watch the trailer"},
	},
	{
		Word: "other", Choice: "Another creative project", Shelf: shelfMedia, Object: "box", Verb: "Open", Called: "Creative project", Noun: "creative project",
		Strip: "Made with", Back: "More about it",
		Yours: "Your creation", Title: "Title", By: "Who made it", Cover: "Picture for the front", Line: "A few words about it", Made: "How it was made",
		Where: "It stays on your own site, and we link to it.", Pool: "Community computers helped to make it",
		Trailer: Offer{"Link to a video", "Watch the video"}, Shop: Offer{"Link to buy it", "Buy it"},
	},
}

// Kinds are the categories that a maker chooses from.
func Kinds() []Kind { return slices.Clone(kinds) }

// KindNamed is the category with this word, and false for a word that is none.
func KindNamed(word string) (Kind, bool) {
	i := slices.IndexFunc(kinds, func(k Kind) bool { return k.Word == word })
	if i < 0 {
		return Kind{}, false
	}
	return kinds[i], true
}

// KindOf is the category with this word. A word that this gateway has never heard, such as one that a newer
// release wrote before a rollback, counts as another creative project.
func KindOf(word string) Kind {
	if k, ok := KindNamed(word); ok {
		return k
	}
	return kinds[len(kinds)-1]
}

// Sign is the icon on the button: an open book for Read, an eye for Look, and the triangle for the rest.
func (k Kind) Sign() string {
	switch k.Verb {
	case "Read":
		return "read"
	case "Look":
		return "look"
	}
	return "play"
}

// Helped is what community computers did for a creation of this kind, before what they did it with: they think in a
// game or an app while it runs, and helped to make the rest.
func (k Kind) Helped() string {
	if k.Word == "game" {
		return "Thinks on"
	}
	return k.Strip
}

// Billed is what the board of a premiere says before the maker's name (premiere_page.go), with the article of the
// category: "A game by", "An app by", "Music by".
func (k Kind) Billed() string {
	switch called := strings.ToLower(k.Called); {
	case k.Word == "music":
		return k.Called + " by"
	case strings.ContainsRune("aeiou", rune(called[0])):
		return "An " + called + " by"
	default:
		return "A " + called + " by"
	}
}

// Whole says that the front shows all of the maker's picture, on a soft copy of itself where the shape is
// another one: a painting, a record or a book is not cut. The picture of a box fills it.
func (k Kind) Whole() bool { return k.Object != "box" }
