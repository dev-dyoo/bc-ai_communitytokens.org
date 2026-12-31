package schedule

import (
	"strings"
	"testing"
	"time"
)

// FuzzParse: a schedule that parses reads back as itself, and its next change is after the time asked
// about and changes the state.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"24/7", "22:00-07:00", Example, "Sa-Mo 10:00-12:00", "Su 00:00-02:00,03:00-24:00", "off", "Mo-Fr 18:00-08:00;",
		strings.Repeat("Mo08:00-12:00,13:00-17:00,18:00-20:00;", 6) + "Su10:00-12:00,14:00-16:00"} {
		f.Add(s, int64(1_804_971_600))
	}
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, spec string, sec int64) {
		s, err := Parse(spec)
		if err != nil {
			return
		}
		again, err := Parse(s.String())
		if err != nil || again.String() != s.String() {
			t.Fatalf("%q reads %q, which reads %q, %v", spec, s, again, err)
		}
		at := time.Unix(sec%(1<<33), 0).In(loc)
		open, next := s.At(at)
		if next.IsZero() {
			return
		}
		if !next.After(at) {
			t.Fatalf("%q at %v: next change %v", s, at, next)
		}
		if then, _ := s.At(next); then == open {
			t.Fatalf("%q at %v: open %v, and still at the next change %v", s, at, open, next)
		}
	})
}
