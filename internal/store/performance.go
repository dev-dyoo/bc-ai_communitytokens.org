package store

import (
	"context"
	"database/sql"
)

// PerfCall is one call that tells how a box performed (ADR 0056, ADR 0058): one made with a key
// other than the box's own, which the box served or failed or whose caller abandoned it
// (sqlOutcome). It is for the pool's order, the box's owner and the operator alone.
type PerfCall struct {
	TS          int64 // the call's arrival, in Unix seconds
	EndMS       int64 // when it ended, in Unix ms
	Box         string
	BoxCreated  int64 // when the box that now holds the name was made, in Unix seconds
	HealthSince int64 // the box's last box-health-reset, in Unix seconds; 0 for never
	Model       string
	Work        string // the kind of work it asked for (Usage.Work); "" on an older row
	Key         string // the key's id; "" on a covered failure, whose record holds none
	Covered     bool   // the box failed the call and the pool went on to another box (relay_failures)
	Judged      bool   // false on a row from before the gateway recorded faults and abandoned chats
	Outcome     string // OutcomeServed, OutcomeFault, OutcomeAbandoned, or OutcomeCancel on an older row
	WordMS      *int   // a served, streamed chat's ms from its slot on the box to the first answer word
	WriteMS     int    // such a chat's ms from its first reasoning or answer word to the last byte; 0 when it has neither
	SpentMS     int    // from the slot to a served call's last byte, or to the end of any other
	Tokens      *int   // the answer's tokens, as the engine reported them
	MediaKind   string // MediaKindImage and so on; "" for a chat, and for a call that was not served
	MediaUnit   string // what MediaQty counts
	MediaQty    *float64
	Arm         string // the arm of an "auto" chat under a test (Usage.Arm), else ""
	Slot        bool   // the box had granted the call a slot, so SpentMS leaves the queue out
}

// PerfCursor is how far PerformanceBatch has read: a row id of the journal and one of
// relay_failures. Both tables only grow, so what lies past it is what is new.
type PerfCursor struct{ calls, failures int64 }

// perfBatch is how many rows of each table one batch looks at. The store has one connection, and a
// batch holds it for a few ms (ADR 0058).
const perfBatch = 2000

// longWaitMS is the wait after which a cancelled call from before the abandoned mark is given: the
// 60 s the gateway waits before it marks a chat in one body. An older row does not say whether the
// chat streamed, so the longer line holds for both.
const longWaitMS = 60_000

// sqlPerfCalls reads the ledger's rows in the order the journal took them, by the journal's id,
// which SQLite never gives twice. A call from before the box was created is an earlier holder's. A
// row with no model reached no engine. NOT INDEXED holds the plan to a search by id: events_kind_ts
// would read every call and sort them.
const sqlPerfCalls = `SELECT e.id, u.ts, e.ts, u.box, b.created_at, b.health_since, u.model, COALESCE(u.work,''), u.key_id, u.box_fault IS NOT NULL, ` +
	sqlOutcome + `, ` + sqlWordMS + `,
CASE WHEN u.status BETWEEN 200 AND 299 AND u.streamed=1 AND u.media_kind='' THEN
  COALESCE(u.last_byte_ms-MIN(COALESCE(u.first_reasoning_ms,u.first_content_ms),COALESCE(u.first_content_ms,u.first_reasoning_ms)),0) ELSE 0 END,
CASE WHEN u.status BETWEEN 200 AND 299 AND u.last_byte_ms>=u.queue_ms THEN u.last_byte_ms-u.queue_ms
  WHEN u.status NOT BETWEEN 200 AND 299 AND u.duration_ms>=u.queue_ms THEN u.duration_ms-u.queue_ms ELSE u.duration_ms END,
u.completion_tokens, u.media_kind, u.media_unit, u.media_qty, COALESCE(u.arm,''), u.queue_ms IS NOT NULL,
u.first_content_ms IS NOT NULL OR (u.first_byte_ms IS NOT NULL AND COALESCE(u.streamed,0)=0)
FROM events e NOT INDEXED CROSS JOIN usage u ON u.id=e.ref CROSS JOIN boxes b ON b.name=u.box
WHERE e.id>? AND e.id<=? AND e.kind='call' AND u.test=0 AND u.model<>'' AND u.ts>=b.created_at AND ` + sqlOthersKey + ` ORDER BY e.id`

// sqlPerfFailures reads the covered failures with their places. LEFT JOIN keeps those of a box that
// is gone, which the cursor has to pass.
const sqlPerfFailures = `SELECT f.rowid, COALESCE(f.after_event,0), f.ts, f.box, COALESCE(b.created_at,0), COALESCE(b.health_since,0), f.model, COALESCE(f.work,''),
COALESCE(f.ts>=b.created_at,0)
FROM relay_failures f LEFT JOIN boxes b ON b.name=f.box WHERE f.rowid>? AND f.rowid<=? ORDER BY f.rowid`

// PerformanceBatch returns the next calls after at that tell how a box performed, in the ledger's
// order, the cursor for the batch after it, and whether more rows wait. It lets the connection go
// between its queries. A covered failure comes after the call that was newest when it was noted, so
// the ledger read in one pass or in many gives one order. Of the rows from before box_fault it
// gives, with Judged false, the calls answered, those that ended in a 5xx, and as OutcomeCancel
// those whose caller left after longWaitMS. As OutcomeCancel with Judged true it gives the "auto"
// chats under a test whose caller left the box's slot before any answer word, for the test's arm B
// alone.
func (s *Store) PerformanceBatch(ctx context.Context, at PerfCursor) (calls []PerfCall, next PerfCursor, more bool, err error) {
	var last PerfCursor
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT MAX(id) FROM events), 0), COALESCE((SELECT MAX(rowid) FROM relay_failures), 0)`).
		Scan(&last.calls, &last.failures); err != nil {
		return nil, at, false, err
	}
	next = PerfCursor{min(at.calls+perfBatch, last.calls), at.failures}
	type failure struct {
		after int64
		call  PerfCall
		ours  bool // the box that failed still holds the name
	}
	var failures []failure
	seen, later := 0, false // later: a failure whose place lies past this batch, as do those behind it
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		f := failure{call: PerfCall{Covered: true, Judged: true, Outcome: OutcomeFault}}
		var id int64
		if err := rows.Scan(&id, &f.after, &f.call.TS, &f.call.Box, &f.call.BoxCreated, &f.call.HealthSince, &f.call.Model, &f.call.Work, &f.ours); err != nil {
			return err
		}
		seen++
		if later = later || f.after > next.calls; later {
			return nil
		}
		f.call.EndMS = f.call.TS * 1000
		next.failures = id
		failures = append(failures, f)
		return nil
	}, sqlPerfFailures, at.failures, min(at.failures+perfBatch, last.failures)); err != nil {
		return nil, at, false, err
	}
	if seen == perfBatch && !later { // the next failures may belong among these calls: stop where these end
		next.calls = max(at.calls, failures[len(failures)-1].after)
	}
	place := func(before int64) { // gives the failures noted before the journal's row before
		for len(failures) > 0 && failures[0].after < before {
			if failures[0].ours {
				calls = append(calls, failures[0].call)
			}
			failures = failures[1:]
		}
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var c PerfCall
		var id int64
		var word, tokens sql.NullInt64
		var qty sql.NullFloat64
		var begun bool // an answer word had come, or the answer in one body
		if err := rows.Scan(&id, &c.TS, &c.EndMS, &c.Box, &c.BoxCreated, &c.HealthSince, &c.Model, &c.Work, &c.Key, &c.Judged, &c.Outcome, &word,
			&c.WriteMS, &c.SpentMS, &tokens, &c.MediaKind, &c.MediaUnit, &qty, &c.Arm, &c.Slot, &begun); err != nil {
			return err
		}
		place(id)
		c.WordMS, c.Tokens = intPtr(word), intPtr(tokens)
		if qty.Valid {
			c.MediaQty = &qty.Float64
		}
		if c.Outcome == OutcomeServed || c.Outcome == OutcomeFault || c.Outcome == OutcomeAbandoned ||
			c.Outcome == OutcomeCancel && (!c.Judged && c.SpentMS >= longWaitMS || c.Judged && c.Arm != "" && c.Slot && !begun) {
			calls = append(calls, c)
		}
		return nil
	}, sqlPerfCalls, at.calls, next.calls); err != nil {
		return nil, at, false, err
	}
	place(next.calls + 1)
	return calls, next, next != last, nil
}

// migrateFailurePlaces gives a covered failure from before after_event its place among the calls:
// after the last one that had ended when the failed call arrived.
func migrateFailurePlaces(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE relay_failures SET after_event=COALESCE((SELECT id FROM events
WHERE kind='call' AND ts<=relay_failures.ts*1000 ORDER BY ts DESC, id DESC LIMIT 1), 0) WHERE after_event IS NULL`)
	return err
}
