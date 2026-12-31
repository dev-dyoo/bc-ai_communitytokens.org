package agent

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/schedule"
)

// The box's weekly sharing hours (#229, ADR 0026): --online saves them in config.json, the one place
// a running agent reads them from, and they follow this computer's clock and time zone.

// readOnline checks --online and normalizes it. The command changes nothing when it cannot be read.
func (e *Env) readOnline() error {
	if !e.OnlineSet {
		return nil
	}
	s, err := schedule.Parse(e.Online)
	if err != nil {
		return event.WithCode(event.CodeUsage, fmt.Errorf("--online: %w", err))
	}
	e.Online = s.String()
	return nil
}

// setOnline puts the hours --online gave into c and says so. 24/7 clears the saved ones. Without the
// flag c keeps what it holds.
func (e Env) setOnline(c *Config) {
	if !e.OnlineSet {
		return
	}
	e.printf("Sharing hours: %s\n", e.Online)
	c.Online = e.Online
	if c.Online == (schedule.Schedule{}).String() {
		c.Online = ""
	}
}

// onlineAlone reports whether --online is the one setting this configure was given.
func (e Env) onlineAlone(model string) bool {
	return e.OnlineSet && model == "" && e.EngineURL == "" && e.EngineKey == "" && !e.AllowTools && !e.AllowToolsSet &&
		!e.AllowEndpointsSet && !e.VouchedOnly && !e.VouchedOnlySet
}

// savedHours reads the hours c holds. None is always open.
func savedHours(c Config) (schedule.Schedule, error) {
	if c.Online == "" {
		return schedule.Schedule{}, nil
	}
	return schedule.Parse(c.Online)
}

// localNow is the time now on this computer's clock, in the time zone it has now, and that zone's
// name: its IANA name, or the offset from UTC when it gives none.
func (e Env) localNow() (now time.Time, zone string) {
	loc, zone := e.Zone()
	now = e.Now().In(loc)
	if zone == "" {
		zone = now.Format("-07:00")
	}
	return now, zone
}

// localZone reads this computer's time zone from TZ, or from the link /etc/localtime. Go reads it
// once per process, so a laptop that travelled would keep the hours of the place it left. On Windows,
// and where neither names a zone, it is the zone the process started with, and name is empty.
func localZone() (loc *time.Location, name string) {
	if runtime.GOOS == "windows" {
		return time.Local, ""
	}
	tz, set := os.LookupEnv("TZ")
	if !set {
		tz, _ = os.Readlink("/etc/localtime")
	} else if tz == "" {
		tz = "UTC"
	}
	return namedZone(tz)
}

// namedZone loads the zone that a TZ value or a link to a zone file names.
func namedZone(tz string) (loc *time.Location, name string) {
	name = strings.TrimPrefix(tz, ":")
	if i := strings.LastIndex(name, "zoneinfo/"); i >= 0 {
		name = name[i+len("zoneinfo/"):]
	}
	if name == "" || name == "Local" {
		return time.Local, ""
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.Local, ""
	}
	return loc, name
}

// changeTime is how a line names the time of a change: the day and the time, with the date when it is
// more than 6 days away.
func changeTime(now, at time.Time) string {
	if at.Sub(now) > 6*24*time.Hour {
		return at.Format("Mon 2 Jan 15:04")
	}
	return at.Format("Mon 15:04")
}

// printHours prints status's lines on the saved hours, and nothing when there are none.
func (e Env) printHours(c Config) {
	s, err := savedHours(c)
	if err != nil {
		e.printf("Schedule: %v; set it again with ct-agent configure --online\n", err)
	}
	if c.Online == "" || err != nil {
		if c.Paused {
			e.printf("Hours: %s\n", pausedByHand)
		}
		return
	}
	now, zone := e.localNow()
	open, next := s.At(now)
	e.printf("Schedule: %s (%s)\nHours: %s\n", s, zone, hoursState{now: now, open: open, next: next, paused: c.Paused}.line())
}

// hoursLine says whether the box serves at now, and when that changes unless next is zero.
func hoursLine(now time.Time, open bool, next time.Time) string {
	line, then := "paused by schedule", "serving again"
	if open {
		line, then = "serving by schedule", "pausing"
	}
	if !next.IsZero() {
		line += "; " + then + " " + changeTime(now, next)
	}
	return line
}

// readHours reads the box's hours and its pause from the configuration again. When the file does not
// read, as while an editor saves it, the box keeps both, and when the hours alone do not, it keeps
// those. One line says so for each new fault.
func (r *runner) readHours() {
	cfg, err := LoadConfig(r.env.ConfigPath)
	s := r.sharing
	if err == nil {
		r.paused = cfg.Paused
		s, err = savedHours(cfg)
	}
	if err != nil {
		if r.badHours != err.Error() {
			r.badHours = err.Error()
			r.say("reading the sharing hours in %s: %v; keeping the hours %s", r.env.ConfigPath, err, r.sharing)
		}
		return
	}
	r.sharing, r.badHours = s, ""
}

// hoursState is the box's sharing hours, and the producer's own pause, at one moment.
type hoursState struct {
	now    time.Time // on the clock of the zone the computer is in
	open   bool
	next   time.Time           // when open changes, zero when unknown
	info   *proto.ScheduleInfo // nil without hours
	paused bool                // by ct-agent pause, whatever the hours say
}

// serving reports whether the box takes calls.
func (h hoursState) serving() bool { return h.open && !h.paused }

func (r *runner) hoursNow() hoursState {
	now, zone := r.env.localNow()
	h := hoursState{now: now, paused: r.paused}
	h.open, h.next = r.sharing.At(now)
	if !r.sharing.Always() {
		h.info = &proto.ScheduleInfo{Spec: r.sharing.String(), Zone: zone}
	}
	return h
}

func (h hoursState) line() string {
	if h.paused {
		return pausedByHand
	}
	return hoursLine(h.now, h.open, h.next)
}

// avail is h as the gateway is told it.
func (h hoursState) avail() *proto.Avail {
	if h.paused { // only the producer knows until when
		return &proto.Avail{State: proto.StatePaused, Reason: proto.ReasonProducer, Schedule: h.info}
	}
	a := &proto.Avail{State: proto.StateServing, Schedule: h.info}
	if !h.open {
		a.State, a.Reason = proto.StatePaused, proto.ReasonSchedule
	}
	if !h.next.IsZero() {
		next := h.next.UTC()
		a.Until = &next
	}
	return a
}

// same reports whether the gateway knows h once it has been told was.
func (h hoursState) same(was hoursState) bool {
	sameHours := h.paused || h.open == was.open && h.next.Equal(was.next) // a pause tells neither
	return h.paused == was.paused && sameHours && (h.info == nil) == (was.info == nil) && (h.info == nil || *h.info == *was.info)
}
