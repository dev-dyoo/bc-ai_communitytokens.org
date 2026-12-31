// Package schedule reads a producer's weekly sharing hours and says whether they are open (#229,
// ADR 0026). The format is a subset of OpenStreetMap's opening_hours:
//
//	24/7
//	22:00-07:00
//	Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00
//
// A rule without days applies every day, and a later rule replaces the windows of the days it names.
// A window whose end comes before its start runs into the next day.
package schedule

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Example is a schedule that every refusal shows.
const Example = "Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00"

const (
	always   = "24/7"
	maxBytes = 256
	dayMins  = 24 * 60
	weekMins = 7 * dayMins
	// ahead is how many days At looks for the next change. Daylight saving can skip the one gap of a
	// week, and the next is then almost 14 days away.
	ahead = 15
)

var dayNames = [7]string{"Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"} // as time.Weekday counts

// window is one stretch of hours, in minutes from the start of its day. end is above dayMins when it
// runs into the next day.
type window struct{ start, end int }

// Schedule is a week of sharing hours. The zero value is always open.
type Schedule struct {
	text string // normalized; "" is always
	days [7][]window
	full bool // the windows leave no gap
}

// Parse reads spec. Its errors quote the part it cannot read.
func Parse(spec string) (Schedule, error) {
	if len(spec) > maxBytes {
		return Schedule{}, fmt.Errorf("the schedule is over %d bytes; it reads like %q", maxBytes, Example)
	}
	if strings.TrimSpace(spec) == always {
		return Schedule{}, nil
	}
	var s Schedule
	var rules []string
	for _, r := range strings.Split(spec, ";") {
		days, windows, text, err := parseRule(strings.TrimSpace(r))
		if err != nil {
			return Schedule{}, err
		}
		for d, named := range days {
			if named {
				s.days[d] = windows
			}
		}
		rules = append(rules, text)
	}
	s.text = strings.Join(rules, "; ")
	if len(s.text) > maxBytes { // it is saved and sent in this form, and read again
		return Schedule{}, fmt.Errorf("the schedule is over %d bytes written out as %q", maxBytes, s.text)
	}
	s.full = s.noGap()
	return s, nil
}

func unread(part string) error {
	return fmt.Errorf("cannot read %q in the schedule; it reads like %q, or %s for always", part, Example, always)
}

// parseRule reads one rule: the days it names, their windows, and its normalized text.
func parseRule(r string) (days [7]bool, windows []window, text string, err error) {
	at := strings.IndexAny(r, "0123456789")
	if at < 0 {
		return days, nil, "", unread(r)
	}
	var names, times []string
	if d := strings.TrimSpace(r[:at]); d == "" {
		days = [7]bool{true, true, true, true, true, true, true}
	} else {
		for _, part := range strings.Split(d, ",") {
			from, to, isRange := strings.Cut(part, "-")
			a, err := parseDay(from)
			if err != nil {
				return days, nil, "", err
			}
			b := a
			if isRange {
				if b, err = parseDay(to); err != nil {
					return days, nil, "", err
				}
			}
			for i := a; ; i = (i + 1) % 7 {
				days[i] = true
				if i == b {
					break
				}
			}
			name := dayNames[a]
			if isRange {
				name += "-" + dayNames[b]
			}
			names = append(names, name)
		}
	}
	for _, part := range strings.Split(r[at:], ",") {
		part = strings.TrimSpace(part)
		from, to, isRange := strings.Cut(part, "-")
		if !isRange {
			return days, nil, "", unread(part)
		}
		start, err := parseTime(from, dayMins-1)
		if err != nil {
			return days, nil, "", err
		}
		end, err := parseTime(to, dayMins)
		if err != nil {
			return days, nil, "", err
		}
		times = append(times, clock(start)+"-"+clock(end))
		if start == end {
			return days, nil, "", fmt.Errorf("%q in the schedule starts and ends at once; a whole day is 00:00-24:00, as in %q", part, Example)
		}
		if end < start {
			end += dayMins
		}
		windows = append(windows, window{start, end})
	}
	text = strings.Join(times, ",")
	if names != nil {
		text = strings.Join(names, ",") + " " + text
	}
	return days, windows, text, nil
}

func parseDay(s string) (int, error) {
	s = strings.TrimSpace(s)
	for i, name := range dayNames {
		if strings.EqualFold(s, name) {
			return i, nil
		}
	}
	return 0, unread(s)
}

// parseTime reads HH:MM as minutes, up to latest.
func parseTime(s string, latest int) (int, error) {
	s = strings.TrimSpace(s)
	if len(s) != 5 || s[2] != ':' {
		return 0, unread(s)
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return 0, unread(s)
		}
	}
	h, m := int(s[0]-'0')*10+int(s[1]-'0'), int(s[3]-'0')*10+int(s[4]-'0')
	if m > 59 || h*60+m > latest {
		return 0, unread(s)
	}
	return h*60 + m, nil
}

func clock(mins int) string { return fmt.Sprintf("%02d:%02d", mins/60, mins%60) }

// noGap reports whether the windows cover every minute of the week.
func (s Schedule) noGap() bool {
	var open [weekMins]bool
	for d, ws := range s.days {
		for _, w := range ws {
			for m := w.start; m < w.end; m++ {
				open[(d*dayMins+m)%weekMins] = true
			}
		}
	}
	return !slices.Contains(open[:], false)
}

// Always reports whether the week has no gap.
func (s Schedule) Always() bool { return s.text == "" || s.full }

// String is the normalized form, "24/7" for the zero value.
func (s Schedule) String() string {
	if s.text == "" {
		return always
	}
	return s.text
}

// At says whether the hours are open at t, on the clock of t's location, and when that next changes.
// next is zero when it never does, or not in the next 15 days.
func (s Schedule) At(t time.Time) (open bool, next time.Time) {
	if s.Always() {
		return true, time.Time{}
	}
	loc := t.Location()
	y, m, d := t.Date()
	type span struct{ start, end time.Time }
	var spans []span
	for i := -1; i <= ahead; i++ { // yesterday's windows may run into today
		day := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC)
		for _, w := range s.days[day.Weekday()] {
			sp := span{instant(day.Add(time.Duration(w.start)*time.Minute), loc), instant(day.Add(time.Duration(w.end)*time.Minute), loc)}
			if sp.start.Before(sp.end) { // else daylight saving skips it
				spans = append(spans, sp)
			}
		}
	}
	slices.SortFunc(spans, func(a, b span) int { return a.start.Compare(b.start) })
	var joined []span
	for _, sp := range spans {
		if n := len(joined); n > 0 && !sp.start.After(joined[n-1].end) {
			if sp.end.After(joined[n-1].end) {
				joined[n-1].end = sp.end
			}
			continue
		}
		joined = append(joined, sp)
	}
	horizon := instant(time.Date(y, m, d+ahead+1, 0, 0, 0, 0, time.UTC), loc)
	for _, sp := range joined {
		switch {
		case t.Before(sp.start):
			return false, sp.start.In(loc)
		case !t.Before(sp.end):
		case sp.end.Before(horizon):
			return true, sp.end.In(loc)
		default: // the windows after it are not built, and one may touch it
			return true, time.Time{}
		}
	}
	return false, time.Time{}
}

// instant is the earliest moment the clock in loc shows wall, which holds the reading as UTC fields.
// When the clock skips that reading, it is the moment of the skip.
func instant(wall time.Time, loc *time.Location) time.Time {
	at := func(near time.Time) time.Time {
		_, offset := near.In(loc).Zone()
		return wall.Add(-time.Duration(offset) * time.Second)
	}
	before, after := at(wall.Add(-24*time.Hour)), at(wall.Add(24*time.Hour))
	first, second := before, after
	if second.Before(first) {
		first, second = second, first
	}
	for _, c := range []time.Time{first, second} {
		if _, offset := c.In(loc).Zone(); c.Add(time.Duration(offset) * time.Second).Equal(wall) {
			return c
		}
	}
	skip, _ := before.In(loc).ZoneBounds()
	return skip
}
