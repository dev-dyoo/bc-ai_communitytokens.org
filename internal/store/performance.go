package store

import (
	"context"
	"database/sql"
)

// PerfCall is one call that tells how a box performed (ADR 0056): one made with a key other than
// the box's own, which the box served or failed or whose caller abandoned it (sqlOutcome). It is
// for the box's owner and the operator alone.
type PerfCall struct {
	TS         int64 // the call's arrival, in Unix seconds
	Box        string
	BoxCreated int64 // when the box that now holds the name was made, in Unix seconds
	Model      string
	Key        string // the key's id; "" on a covered failure, whose record holds none
	Covered    bool   // the box failed the call and the pool went on to another box (relay_failures)
	Judged     bool   // false on a served row from before the gateway recorded faults and abandoned chats
	Outcome    string // OutcomeServed, OutcomeFault or OutcomeAbandoned
	WordMS     *int   // a served, streamed chat's ms from its slot on the box to the first answer word
}

// PerfCursor is how far PerformanceBatch has read: a row id of the journal and one of
// relay_failures. Both tables only grow, so what lies past it is what is new.
type PerfCursor struct{ calls, failures int64 }

// perfBatch is how many rows of each table one batch looks at. The store has one connection, and a
// batch holds it for a few ms, 7 at most when measured (ADR 0056).
const perfBatch = 2000

// sqlPerfCalls reads the ledger's rows in the order the journal took them, by the journal's id,
// which SQLite never gives twice. A call from before the box was created is an earlier holder's. A row with no
// model reached no engine. A box-health-reset leaves these figures alone. NOT INDEXED holds the plan
// to a search by id: events_kind_ts would read every call and sort them.
const sqlPerfCalls = `SELECT u.ts, u.box, b.created_at, u.model, u.key_id, u.box_fault IS NOT NULL, ` + sqlOutcome + `, ` + sqlWordMS + `
FROM events e NOT INDEXED CROSS JOIN usage u ON u.id=e.ref CROSS JOIN boxes b ON b.name=u.box
WHERE e.id>? AND e.id<=? AND e.kind='call' AND u.test=0 AND u.model<>'' AND u.ts>=b.created_at AND ` + sqlOthersKey + ` ORDER BY e.id`

const sqlPerfFailures = `SELECT f.ts, f.box, b.created_at, f.model
FROM relay_failures f CROSS JOIN boxes b ON b.name=f.box
WHERE f.rowid>? AND f.rowid<=? AND f.ts>=b.created_at ORDER BY f.rowid`

// PerformanceBatch returns the next calls after at that tell how a box performed, the cursor for
// the batch after it, and whether more rows wait. It lets the connection go between its queries.
// Of the rows from before box_fault it gives the served ones, with Judged false: a 5xx there may be
// a planned rest, and an abandoned chat looks like any other cancel.
func (s *Store) PerformanceBatch(ctx context.Context, at PerfCursor) (calls []PerfCall, next PerfCursor, more bool, err error) {
	var last PerfCursor
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT MAX(id) FROM events), 0), COALESCE((SELECT MAX(rowid) FROM relay_failures), 0)`).
		Scan(&last.calls, &last.failures); err != nil {
		return nil, at, false, err
	}
	next = PerfCursor{min(at.calls+perfBatch, last.calls), min(at.failures+perfBatch, last.failures)}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var c PerfCall
		var word sql.NullInt64
		if err := rows.Scan(&c.TS, &c.Box, &c.BoxCreated, &c.Model, &c.Key, &c.Judged, &c.Outcome, &word); err != nil {
			return err
		}
		c.WordMS = intPtr(word)
		if c.Outcome == OutcomeServed || c.Judged && (c.Outcome == OutcomeFault || c.Outcome == OutcomeAbandoned) {
			calls = append(calls, c)
		}
		return nil
	}, sqlPerfCalls, at.calls, next.calls); err != nil {
		return nil, at, false, err
	}
	if err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		c := PerfCall{Covered: true, Judged: true, Outcome: OutcomeFault}
		if err := rows.Scan(&c.TS, &c.Box, &c.BoxCreated, &c.Model); err != nil {
			return err
		}
		calls = append(calls, c)
		return nil
	}, sqlPerfFailures, at.failures, next.failures); err != nil {
		return nil, at, false, err
	}
	return calls, next, next != last, nil
}
