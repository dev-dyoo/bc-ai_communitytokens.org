package schedule

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones, on a computer that has none
)

// wall is the layout of the times below, read in the test's zone.
const wall = "2006-01-02 15:04"

func mustParse(t *testing.T, spec string) Schedule {
	t.Helper()
	s, err := Parse(spec)
	if err != nil {
		t.Fatalf("Parse(%q): %v", spec, err)
	}
	return s
}

func denver(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestParseNormalizes(t *testing.T) {
	for in, want := range map[string]string{
		"24/7":                                "24/7",
		" 24/7 ":                              "24/7",
		"22:00-07:00":                         "22:00-07:00",
		"sa-mo 10:00-12:00":                   "Sa-Mo 10:00-12:00",
		"mo-fr 18:00-08:00;sa,su 00:00-24:00": "Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00",
		"  MO , we-FR   08:00 - 09:00 ,  18:00-20:00 ": "Mo,We-Fr 08:00-09:00,18:00-20:00",
		"Mo-Fr 18:00-08:00; Fr 18:00-24:00":            "Mo-Fr 18:00-08:00; Fr 18:00-24:00",
	} {
		s, err := Parse(in)
		if err != nil || s.String() != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", in, s, err, want)
		}
	}
	if got := (Schedule{}).String(); got != "24/7" {
		t.Errorf("the zero value reads %q", got)
	}
}

// TestParseRefuses: each refusal quotes the part that cannot be read and gives an example.
func TestParseRefuses(t *testing.T) {
	for in, quoted := range map[string]string{
		"":                                 `""`,
		"off":                              `"off"`,
		"Mo":                               `"Mo"`,
		"Mo off":                           `"Mo off"`,
		"8:00-09:00":                       `"8:00"`,
		"25:00-26:00":                      `"25:00"`,
		"24:00-08:00":                      `"24:00"`,
		"18:60-19:00":                      `"18:60"`,
		"18:00-24:01":                      `"24:01"`,
		"18:00":                            `"18:00"`,
		"PH 10:00-12:00":                   `"PH"`,
		"Mo-Xx 10:00-12:00":                `"Xx"`,
		"Mo 10:00-12:00 off":               `"12:00 off"`,
		"Mo-Fr 18:00-08:00;":               `""`,
		"24/7; Mo 10:00-12:00":             `"24/7"`,
		"08:00-08:00":                      `"08:00-08:00"`,
		"Mo 10:00-12:00,":                  `""`,
		"Mo,, 10:00-12:00":                 `""`,
		strings.Repeat("22:00-07:00;", 22): "", // 264 bytes
	} {
		_, err := Parse(in)
		if err == nil {
			t.Errorf("Parse(%q) took it", in)
			continue
		}
		if !strings.Contains(err.Error(), quoted) || !strings.Contains(err.Error(), Example) {
			t.Errorf("Parse(%q): %v\nwant it to quote %s and hold %q", in, err, quoted, Example)
		}
	}
	if _, err := Parse("08:00-08:00"); err == nil || !strings.Contains(err.Error(), "00:00-24:00") {
		t.Errorf("a window of no length: %v, want 00:00-24:00 suggested", err)
	}
	// Written out, with its spaces, this one passes the limit: 253 bytes become 266.
	var long string
	for _, d := range []string{"Mo", "Tu", "We", "Th", "Fr", "Sa"} {
		long += d + "08:00-12:00,13:00-17:00,18:00-20:00;"
	}
	if s, err := Parse(long + "Su10:00-12:00,14:00-16:00"); err == nil || !strings.Contains(err.Error(), "written out") {
		t.Errorf("a schedule that grows past the limit: %q, %v", s, err)
	}
	at256 := strings.Repeat(" ", 256-len("22:00-07:00")) + "22:00-07:00"
	mustParse(t, at256)
	if _, err := Parse(" " + at256); err == nil {
		t.Error("257 bytes were taken")
	}
}

func TestAlways(t *testing.T) {
	for spec, want := range map[string]bool{
		"24/7": true, "00:00-24:00": true, "00:00-12:00,12:00-24:00": true, "12:00-11:59": false,
		"18:00-08:00": false, "Mo-Sa 00:00-24:00": false, "24/7 ": true,
	} {
		if got := mustParse(t, spec).Always(); got != want {
			t.Errorf("%q: Always %v, want %v", spec, got, want)
		}
	}
	if open, next := mustParse(t, "00:00-24:00").At(time.Now()); !open || !next.IsZero() {
		t.Errorf("a week with no gap: open %v, next %v", open, next)
	}
}

type atCase struct {
	name, spec, at string
	open           bool
	next           string // "" is none
}

func checkAt(t *testing.T, loc *time.Location, cases []atCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at, err := time.ParseInLocation(wall, tc.at, loc)
			if err != nil {
				t.Fatal(err)
			}
			open, next := mustParse(t, tc.spec).At(at)
			got := ""
			if !next.IsZero() {
				got = next.In(loc).Format(wall)
			}
			if open != tc.open || got != tc.next {
				t.Errorf("%q at %s: open %v, next %q; want %v, %q", tc.spec, tc.at, open, got, tc.open, tc.next)
			}
		})
	}
}

// TestAt: 4 January 2027 is a Monday.
func TestAt(t *testing.T) {
	const night, week = "22:00-07:00", "Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00"
	const friday = "Mo-Fr 18:00-08:00; Fr 18:00-24:00"
	checkAt(t, denver(t), []atCase{
		{"always", "24/7", "2027-01-04 12:00", true, ""},
		{"outside", night, "2027-01-04 12:00", false, "2027-01-04 22:00"},
		{"inside, before midnight", night, "2027-01-04 23:00", true, "2027-01-05 07:00"},
		{"inside, after midnight", night, "2027-01-05 01:00", true, "2027-01-05 07:00"},
		{"open at the start", night, "2027-01-04 22:00", true, "2027-01-05 07:00"},
		{"closed at the end", night, "2027-01-05 07:00", false, "2027-01-05 22:00"},
		{"Friday's window on Saturday", "Fr 22:00-02:00", "2027-01-09 01:59", true, "2027-01-09 02:00"},
		{"Friday's window has ended", "Fr 22:00-02:00", "2027-01-09 02:00", false, "2027-01-15 22:00"},
		{"a later rule takes the day over", friday, "2027-01-09 01:00", false, "2027-01-11 18:00"},
		{"windows that touch are one", week, "2027-01-08 19:00", true, "2027-01-11 00:00"},
		{"Monday morning is Sunday's no more", week, "2027-01-11 00:00", false, "2027-01-11 18:00"},
		{"windows that overlap are one", "10:00-14:00,12:00-16:00", "2027-01-04 11:00", true, "2027-01-04 16:00"},
		{"an end at 00:00 is midnight", "18:00-00:00", "2027-01-04 19:00", true, "2027-01-05 00:00"},
		{"across the new year", "Th 22:00-02:00", "2027-01-01 01:00", true, "2027-01-01 02:00"},
	})
}

// TestAtDaylightSaving: in Denver in 2027 the clock skips 02:00 to 03:00 on Sunday 14 March, and
// reads 01:00 to 02:00 twice on Sunday 7 November.
func TestAtDaylightSaving(t *testing.T) {
	loc := denver(t)
	const gap = "Mo-Sa 00:00-24:00; Su 00:00-02:00,03:00-24:00"
	checkAt(t, loc, []atCase{
		{"a skipped start opens at 03:00", "02:30-05:00", "2027-03-14 01:00", false, "2027-03-14 03:00"},
		{"a skipped end closes at 03:00", "22:00-02:30", "2027-03-14 01:59", true, "2027-03-14 03:00"},
		{"a skipped window never opens", "02:10-02:50", "2027-03-14 01:00", false, "2027-03-15 02:10"},
		{"a skipped gap never closes", gap, "2027-03-14 01:00", true, "2027-03-21 02:00"},
		{"a skipped gap, from the last one's end", gap, "2027-03-07 03:00", true, "2027-03-21 02:00"},
	})

	// The night 01:30 comes twice: count the changes over the day, minute by minute.
	s := mustParse(t, "01:30-02:30")
	var changes []string
	was := false
	for at := time.Date(2027, 11, 7, 0, 0, 0, 0, loc); at.Day() == 7; at = at.Add(time.Minute) {
		open, next := s.At(at)
		if open != was {
			changes = append(changes, at.UTC().Format("15:04"))
			was = open
		}
		if !next.After(at) {
			t.Fatalf("at %v the next change is %v", at, next)
		}
	}
	if got := strings.Join(changes, " "); got != "07:30 09:30" { // 01:30 MDT and 02:30 MST
		t.Errorf("changes at %q UTC, want one opening and one closing", got)
	}
}
