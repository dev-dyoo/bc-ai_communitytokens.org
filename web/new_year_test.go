package web

import (
	"strings"
	"testing"
)

// TestNewYearGreeting: with a new year to greet, the greeting leads the ticker and its hidden copy, and the three
// lines follow as they are. Without one the page has no trace of it.
func TestNewYearGreeting(t *testing.T) {
	page := string(HomePage(Shelf{NewYear: 2027}))
	runs := parsePage(t, "index.html", page).find(byClass("run"))
	if len(runs) != 2 || runs[1].attr["aria-hidden"] != "true" {
		t.Fatalf("%d runs in the ticker, want the lines and their hidden copy", len(runs))
	}
	want := "Happy New Year 2027 1999: The People Shared Music. 2026: The People Share Compute. The Next Frontier: Community-Powered Intelligence."
	for _, run := range runs {
		if got := words(run); got != want {
			t.Errorf("the ticker says %q, want %q", got, want)
		}
	}
	if page := string(HomePage(Shelf{})); strings.Contains(page, "Happy New Year") || strings.Contains(page, "festive") {
		t.Error("the page greets a new year on an ordinary day")
	}
}
