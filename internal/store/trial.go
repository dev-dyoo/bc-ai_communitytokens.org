package store

import (
	"context"
	"database/sql"
)

// TrialCall is one chat's ledger row as a test of the pool's order counts it (ADR 0106). It is for the
// operator alone.
type TrialCall struct {
	TS     int64  // the call's arrival, in Unix seconds
	Arm    string // a or b, "" on a chat the test did not cover (Usage.Arm)
	Box    string
	Model  string
	KeyID  string
	Status int
	BoxMS  int // from the box's slot to a served call's last byte, or to the end of any other; 0 for a call with no slot on its row
	Tokens *int
}

// sqlTrialCalls reads the chats that arrived from one second up to another, test boxes left out.
// INDEXED BY holds the plan to a search of usage_ts, however long the ledger grows.
const sqlTrialCalls = `SELECT ts, COALESCE(arm,''), box, model, key_id, status,
COALESCE(MAX(CASE WHEN status BETWEEN 200 AND 299 THEN COALESCE(last_byte_ms,duration_ms) ELSE duration_ms END-queue_ms,0),0), completion_tokens
FROM usage INDEXED BY usage_ts WHERE ts>=? AND ts<? AND work='chat' AND test=0 ORDER BY ts, rowid`

// TrialCalls returns the chats that arrived in the Unix seconds from from up to to, in the order they
// came. It holds the store's one connection while it reads, so the caller asks for a day at a time.
func (s *Store) TrialCalls(ctx context.Context, from, to int64) ([]TrialCall, error) {
	var out []TrialCall
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var c TrialCall
		var tokens sql.NullInt64
		if err := rows.Scan(&c.TS, &c.Arm, &c.Box, &c.Model, &c.KeyID, &c.Status, &c.BoxMS, &tokens); err != nil {
			return err
		}
		c.Tokens = intPtr(tokens)
		out = append(out, c)
		return nil
	}, sqlTrialCalls, from, to)
	return out, err
}
