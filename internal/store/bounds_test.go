package store

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// TestModelNameIsHeldWhereItIsWritten (ADR 0110): a row of the ledger and a covered failure keep the
// first 200 characters of a model's name, whole characters each, and a shorter name stays as it is.
func TestModelNameIsHeldWhereItIsWritten(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 31, 3, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(ctx, Box{Name: "sev", CreatedAt: at.Add(-time.Hour)}))
	for i, tc := range [][2]string{
		{"qwen4:35b-a3b", "qwen4:35b-a3b"},
		{strings.Repeat("a", MaxModelName), strings.Repeat("a", MaxModelName)},
		{strings.Repeat("語", MaxModelName+1), strings.Repeat("語", MaxModelName)},
		{"x" + strings.Repeat("é", 250000), "x" + strings.Repeat("é", MaxModelName-1)},
	} {
		name, want, id := tc[0], tc[1], strconv.Itoa(i)
		must(t, s.InsertUsage(ctx, Usage{ID: id, TS: at, Box: "sev", KeyID: "k", Model: name, Status: 200}))
		var got string
		must(t, s.db.QueryRowContext(ctx, `SELECT model FROM usage WHERE id=?`, id).Scan(&got))
		if got != want {
			t.Errorf("the ledger keeps %d bytes of a name of %d, want %d", len(got), len(name), len(want))
		}
		must(t, s.RecordRelayFailure(ctx, at, "sev", name, "chat"))
		must(t, s.db.QueryRowContext(ctx, `SELECT model FROM relay_failures ORDER BY rowid DESC LIMIT 1`).Scan(&got))
		if got != want {
			t.Errorf("a covered failure keeps %d bytes of a name of %d, want %d", len(got), len(name), len(want))
		}
	}
}

// TestShowcaseRoom (ADR 0110): the pages of one publisher and those of the gateway each have a total.
// A page that takes the place of another counts the difference, one that is no larger always goes in,
// and a small page counts as ShowcasePageLeast.
func TestShowcaseRoom(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 31, 3, 0, 0, 0, time.UTC)
	const unit = ShowcasePageLeast
	put := func(owner, id string, units int, room ShowcaseRoom) error {
		at = at.Add(time.Minute)
		return s.PublishShowcase(ctx, Showcase{ID: id, OwnerID: owner, Title: "T", UpdatedAt: at, HTML: strings.Repeat("A", units*unit)}, room)
	}
	room := ShowcaseRoom{Publisher: 4 * unit, Gateway: 6 * unit}
	must(t, put("key:ada", "ada-one", 3, room))
	if err := put("key:ada", "ada-two", 2, room); !errors.Is(err, ErrShowcasePublisherFull) {
		t.Errorf("a fifth unit for a publisher with 4: %v, want ErrShowcasePublisherFull", err)
	}
	if _, err := s.GetShowcase(ctx, "ada-two"); !errors.Is(err, ErrNoRows) {
		t.Errorf("a refused page is stored: %v", err)
	}
	must(t, put("key:ada", "ada-one", 4, room)) // one unit more, up to the total
	if err := put("key:ada", "ada-one", 5, room); !errors.Is(err, ErrShowcasePublisherFull) {
		t.Errorf("a page that grows past the total: %v, want ErrShowcasePublisherFull", err)
	}
	must(t, put("key:bo", "bo-one", 2, room))
	if err := put("key:cy", "cy-one", 1, room); !errors.Is(err, ErrShowcaseGatewayFull) {
		t.Errorf("a seventh unit on a gateway with 6: %v, want ErrShowcaseGatewayFull", err)
	}
	tight := ShowcaseRoom{Publisher: unit, Gateway: unit}
	must(t, put("key:ada", "ada-one", 4, tight)) // the steward lowered the totals: a page may keep its size
	must(t, put("key:ada", "ada-one", 1, tight))
	use, err := s.ShowcaseUse(ctx)
	must(t, err)
	if use.Pages != 2 || use.Bytes != 3*unit || use.LargestPublisher != 2*unit {
		t.Errorf("use = %+v, want 2 pages, 3 units and 2 for the largest publisher", use)
	}

	small := func(id string) error {
		return s.PublishShowcase(ctx, Showcase{ID: id, OwnerID: "key:di", Title: "T", UpdatedAt: at, HTML: "<p>hi"}, ShowcaseRoom{Publisher: 2 * unit, Gateway: 100 * unit})
	}
	must(t, small("di-one"))
	must(t, small("di-two"))
	if err := small("di-three"); !errors.Is(err, ErrShowcasePublisherFull) {
		t.Errorf("a third small page in room for two: %v, want ErrShowcasePublisherFull", err)
	}
}

// TestShowcaseSumsLeaveThePagesUnread (ADR 0110): adding up the pages takes the same memory whatever they
// hold. The connection here refuses every value and every row of more than 64 KiB, also one inside a sort,
// so a sum that carried a page along would fail.
func TestShowcaseSumsLeaveThePagesUnread(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	const page = 2 * ShowcasePageLeast
	for i, owner := range []string{"key:ada", "key:bo", "key:ada"} {
		must(t, s.UpsertShowcase(ctx, Showcase{ID: "page-" + strconv.Itoa(i), OwnerID: owner, Title: "T", HTML: strings.Repeat("A", page), UpdatedAt: time.Unix(1, 0)}))
	}
	c, err := s.db.Conn(ctx) // the one connection of the store
	must(t, err)
	const limitLength = 0 // SQLITE_LIMIT_LENGTH
	_, err = sqlite.Limit(c, limitLength, 64<<10)
	must(t, err)
	must(t, c.Close())
	if _, err := s.GetShowcase(ctx, "page-0"); err == nil {
		t.Fatal("the connection reads a whole page, so this test shows no more than the sums")
	}

	use, err := s.ShowcaseUse(ctx)
	if want := (ShowcaseUse{Pages: 3, Bytes: 3 * page, LargestPublisher: 2 * page}); err != nil || use != want {
		t.Errorf("ShowcaseUse = %+v, %v, want %+v", use, err, want)
	}
	small := Showcase{ID: "small", OwnerID: "key:bo", Title: "T", HTML: "<p>hi", UpdatedAt: time.Unix(1, 0)}
	if err := s.PublishShowcase(ctx, small, ShowcaseRoom{Publisher: 3 * page, Gateway: 3 * page}); !errors.Is(err, ErrShowcaseGatewayFull) {
		t.Errorf("a page past the gateway's total: %v, want ErrShowcaseGatewayFull", err)
	}
	must(t, s.PublishShowcase(ctx, small, ShowcaseRoom{Publisher: 2 * page, Gateway: 4 * page}))
}

func TestRemoveShowcase(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	must(t, s.UpsertShowcase(ctx, Showcase{ID: "ada-one", OwnerID: "key:ada", Publisher: "ada", Title: "T", HTML: "<p>hi", UpdatedAt: time.Unix(1, 0)}))
	must(t, s.UpsertShowcase(ctx, Showcase{ID: "ada-two", OwnerID: "key:ada", Publisher: "ada", Title: "T", HTML: "<p>hi", UpdatedAt: time.Unix(1, 0)}))
	publisher, size, err := s.RemoveShowcase(ctx, "ada-one")
	if err != nil || publisher != "ada" || size != 5 {
		t.Errorf("RemoveShowcase = %q, %d, %v, want ada, 5", publisher, size, err)
	}
	if _, _, err := s.RemoveShowcase(ctx, "ada-one"); !errors.Is(err, ErrNoRows) {
		t.Errorf("a page removed twice: %v, want ErrNoRows", err)
	}
	if left, err := s.ListShowcases(ctx); err != nil || len(left) != 1 || left[0].ID != "ada-two" {
		t.Errorf("left: %+v, %v", left, err)
	}
}

// TestPruneEnrollments (ADR 0110): an enrollment that brought no box goes once it ended before the
// given time, and a confirmed one keeps its row with the hardware alone, which the badges read.
func TestPruneEnrollments(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 31, 3, 0, 0, 0, time.UTC)
	old, fresh := now.Add(-time.Second), now.Add(time.Second)
	const card = `{"Hostname":"den","Hardware":{"Chip":"M4","MemoryGB":48,"GPU":"M4"},"Models":[{"Name":"qwen4"}]}`
	for code, e := range map[string]Enrollment{
		"waiting-old": {State: "waiting", ExpiresAt: old}, "waiting-new": {State: "waiting", ExpiresAt: fresh},
		"redeemed-old": {State: "redeemed", ExpiresAt: old, MachineJSON: card}, "expired-old": {State: "expired", ExpiresAt: old, MachineJSON: card},
		"expired-new":   {State: "expired", ExpiresAt: fresh, MachineJSON: card},
		"confirmed-old": {State: "confirmed", ExpiresAt: old, MachineJSON: card}, "confirmed-new": {State: "confirmed", ExpiresAt: fresh, MachineJSON: card},
		"confirmed-odd": {State: "confirmed", ExpiresAt: old, MachineJSON: "no json"}, "confirmed-none": {State: "confirmed", ExpiresAt: old},
	} {
		e.Code, e.Box, e.BoxTokenHash = code, "den", "t-"+code
		must(t, s.InsertEnrollment(ctx, e))
	}
	want := map[string]string{"waiting-new": "", "expired-new": card, "confirmed-new": card, "confirmed-odd": "no json", "confirmed-none": "",
		"confirmed-old": `{"Hardware":{"Chip":"M4","MemoryGB":48,"GPU":"M4"}}`}
	for range 2 { // a second run changes no more
		must(t, s.PruneEnrollments(ctx, now))
		for _, code := range []string{"waiting-old", "redeemed-old", "expired-old"} {
			if _, err := s.GetEnrollment(ctx, code); !errors.Is(err, ErrNoRows) {
				t.Errorf("%s is still there: %v", code, err)
			}
		}
		for code, machine := range want {
			if e, err := s.GetEnrollment(ctx, code); err != nil || e.MachineJSON != machine || e.BoxTokenHash != "t-"+code {
				t.Errorf("%s: %q %q %v, want %q", code, e.MachineJSON, e.BoxTokenHash, err, machine)
			}
		}
	}
}

func TestDisk(t *testing.T) {
	s, _ := openTest(t)
	free, size, err := s.Disk()
	if err != nil {
		t.Fatal(err)
	}
	if free <= 0 || size < free {
		t.Errorf("Disk = %d free of %d", free, size)
	}
}
