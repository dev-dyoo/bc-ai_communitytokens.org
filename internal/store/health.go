package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"
)

// HealthTally is one box and model's results over a window, as the pool's ordering and admin
// box-health read them (ADR 0054). They are the operator's alone.
type HealthTally struct {
	Box, Model string
	Served     int   // answered 2xx
	Faults     int   // failed through the box
	Abandoned  int   // the caller left a chat after a long wait with no answer
	Cancels    int   // the caller left sooner, after an answer began, or a call that is no chat (499)
	Other      int   // refused for the caller's part, a full or resting box, or the gateway: no verdict on the box
	WordMS     []int // per served, streamed chat: ms from its slot on the box to the first answer word, rising
}

// The outcomes sqlOutcome gives a call; it calls the rest "other".
const (
	OutcomeServed    = "served"
	OutcomeFault     = "fault"
	OutcomeAbandoned = "abandoned"
	OutcomeCancel    = "cancel"
)

// sqlOutcome is a ledger row u's outcome, and sqlWordMS the ms from its slot on the box to the first
// answer word, NULL when it is no served, streamed chat with that mark. The pool's ordering, admin
// box-health and the performance figures (performance.go) all read these two.
const (
	sqlOutcome = `CASE WHEN u.status BETWEEN 200 AND 299 THEN 'served' WHEN COALESCE(u.box_fault, u.status>=500) THEN 'fault'
  WHEN u.abandoned THEN 'abandoned' WHEN u.status=499 THEN 'cancel' ELSE 'other' END`
	sqlWordMS = `CASE WHEN u.status BETWEEN 200 AND 299 AND u.streamed=1 AND u.media_kind='' THEN u.first_content_ms-u.queue_ms END`
)

// sqlHealthCalls counts the calls that arrived at or after a time by box, model, outcome and time
// to the first answer word. Test rows, and rows from before the box was created or up to its last
// reset (ResetBoxHealth), are left out. A row with no model
// reached no engine: its box was offline. The word's time leaves out the wait for a slot, and with
// it any box the pool tried earlier. INDEXED BY and CROSS JOIN hold the plan to a search of
// usage_ts from the window's start, however long the ledger grows.
const sqlHealthCalls = `SELECT u.box, u.model, ` + sqlOutcome + `, ` + sqlWordMS + `, COUNT(*)
FROM usage u INDEXED BY usage_ts CROSS JOIN boxes b ON b.name=u.box
WHERE u.ts>=? AND u.ts>=b.created_at AND u.ts>b.health_since AND u.test=0 AND u.model<>'' GROUP BY 1,2,3,4 ORDER BY 1,2,3,4`

// sqlHealthFailures counts the relay failures the pool covered at or after a time, by box and
// model.
const sqlHealthFailures = `SELECT f.box, f.model, COUNT(*)
FROM relay_failures f INDEXED BY relay_failures_ts CROSS JOIN boxes b ON b.name=f.box
WHERE f.ts>=? AND f.ts>=b.created_at AND f.ts>b.health_since GROUP BY 1,2`

// RecordRelayFailure notes that box failed a pool call for model that arrived at at and asked for
// work, a kind of work as Usage.Work names it, and that the
// pool went on to another box. The ledger holds one row for the call, under the box that ended it,
// so this count is the operator's and the owner's alone. after_event gives it a place among the
// journal's calls, so every reader meets the two in one order.
func (s *Store) RecordRelayFailure(ctx context.Context, at time.Time, box, model, work string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO relay_failures(ts,box,model,work,after_event) VALUES(?,?,?,NULLIF(?,''),COALESCE((SELECT MAX(id) FROM events),0))`,
		at.Unix(), box, FirstRunes(model, MaxModelName), work)
	return err
}

// ResetBoxHealth starts the box's record afresh, for every model: BoxHealth leaves out its calls and
// covered failures up to and including at's second. The rows stay in the ledger, and the mark goes
// with the box's row when its name is released. sql.ErrNoRows if unknown.
func (s *Store) ResetBoxHealth(ctx context.Context, name string, at time.Time) error {
	return noRows(s.db.ExecContext(ctx, `UPDATE boxes SET health_since=? WHERE name=?`, at.Unix(), name))
}

// BoxHealth returns the tally of each box and model with a call at or after since, by box and
// then model.
func (s *Store) BoxHealth(ctx context.Context, since time.Time) ([]HealthTally, error) {
	out := []HealthTally{}
	at := map[[2]string]int{}
	tally := func(box, model string) *HealthTally {
		i, ok := at[[2]string{box, model}]
		if !ok {
			i = len(out)
			at[[2]string{box, model}] = i
			out = append(out, HealthTally{Box: box, Model: model})
		}
		return &out[i]
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var box, model, outcome string
		var word sql.NullInt64
		var n int
		if err := rows.Scan(&box, &model, &outcome, &word, &n); err != nil {
			return err
		}
		h := tally(box, model)
		switch outcome {
		case OutcomeServed:
			h.Served += n
			if word.Valid {
				h.WordMS = append(h.WordMS, slices.Repeat([]int{int(word.Int64)}, n)...)
			}
		case OutcomeFault:
			h.Faults += n
		case OutcomeAbandoned:
			h.Abandoned += n
		case OutcomeCancel:
			h.Cancels += n
		default:
			h.Other += n
		}
		return nil
	}, sqlHealthCalls, since.Unix()); err != nil {
		return nil, err
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var box, model string
		var n int
		if err := rows.Scan(&box, &model, &n); err != nil {
			return err
		}
		tally(box, model).Faults += n
		return nil
	}, sqlHealthFailures, since.Unix()); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b HealthTally) int {
		return cmp.Or(cmp.Compare(a.Box, b.Box), cmp.Compare(a.Model, b.Model))
	})
	return out, nil
}
