package web

import (
	"slices"
	"strings"
	"testing"
)

// TestHomePageInFront: the entries that the steward put in front stand first of the makers' boxes on the
// landing page, and one place or more stays with the newest. The big one takes the first and largest place,
// before ours.
func TestHomePageInFront(t *testing.T) {
	var ours []string
	for _, e := range Entries() {
		ours = append(ours, e.Name)
	}
	makers := guests(9) // the newest first
	for _, i := range []int{5, 7, 8} {
		makers[i].Front = true
	}
	ours = ours[:7] // the last of ours makes room
	s := homeShelf(t, string(HomePage(Shelf{Makers: makers, Add: Add{Takes: true}})))
	if got, want := slotsOf(s), append(slices.Clone(ours), "guest-006", "guest-008", "guest-009", "guest-001", "room"); !slices.Equal(got, want) {
		t.Errorf("the shelf holds %q, want %q", got, want)
	}
	makers[7].Big = true
	page := string(HomePage(Shelf{Makers: makers, Add: Add{Takes: true}}))
	s = homeShelf(t, page)
	if got, want := slotsOf(s), append(append([]string{"guest-008"}, ours...), "guest-006", "guest-009", "guest-001", "room"); !slices.Equal(got, want) {
		t.Errorf("with a big one the shelf holds %q, want %q", got, want)
	}
	covers := s.find(byTag("img"))
	first := slices.IndexFunc(covers, func(n *node) bool { return strings.Contains(n.attr["src"], "guest-008") })
	if first < 0 || !strings.HasSuffix(covers[first].attr["sizes"], "320px") || !strings.Contains(covers[first].attr["sizes"], "(max-width: 1239px) 240px") {
		t.Error("the big box has no cover for its size")
	}
	if !strings.Contains(page, "By Sev Geraskin.") {
		t.Error("the line under the shelf credits our boxes to somebody else")
	}
	if makers[0].Name != "guest-001" {
		t.Error("the page changed the list that it was given")
	}
}

// TestShowcaseInFront: on the Showcase those in front stand before the ones with the strip.
func TestShowcaseInFront(t *testing.T) {
	makers := guests(60)
	makers[1].Pool, makers[58].Front = true, true
	for page, want := range map[int]string{1: "guest-059 guest-002 guest-001", 2: "guest-048 guest-049 guest-050"} {
		var got []string
		for _, b := range onShelf(t, string(ShowcasePage(Shelf{Makers: makers, Page: page}))) {
			if name := b.attr["data-entry"]; strings.HasPrefix(name, "guest-") {
				got = append(got, name)
			}
		}
		if strings.Join(got[:3], " ") != want {
			t.Errorf("page %d begins with %q, want %q", page, got[:3], want)
		}
	}
}

// TestHomePageCounts: the way to the Showcase says how many creations stand there beside the ones on the page.
func TestHomePageCounts(t *testing.T) {
	for n, want := range map[int]string{
		0: ", one more creation", // the last of ours made room
		1: ", 2 more creations",  // the last two did
		3: "",
		6: ", 3 more creations", // the last of ours, and two of the six
		9: ", 6 more creations",
	} {
		s := homeShelf(t, string(HomePage(Shelf{Makers: guests(n), Add: Add{Takes: true}})))
		links := s.find(byTag("a"))
		want = "See the whole Showcase with books and creative media" + want
		if a := links[len(links)-1]; a.attr["href"] != "/showcase" || words(a) != want {
			t.Errorf("with %d boxes of makers the button says %q, want %q", n, words(a), want)
		}
	}
	if strings.Contains(string(HomePage(Shelf{Uncounted: true, Makers: guests(9), Add: Add{Takes: true}})), "more creations") {
		t.Error("the button counts entries that the gateway could not read")
	}
}
