package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// The running totals (ADR 0112). usage_totals holds the sums of the served rows (status 2xx) of usage, one row
// for each scope and box name, so a lifetime total is read from its own row however long the ledger is:
//
//   - all: every served row under the name, whoever held it
//   - public: the same without test rows
//   - box: the rows since the box that holds the name now was created
//   - counted: those of them that count toward the badges and the leaderboard (sqlCountedRow)
//
// Triggers keep them: one adds each new usage row in the transaction that writes it, and one makes the last
// two scopes afresh when a name gets a new box. They stand in the file, so they also run for a gateway from
// before this table. The program changes and deletes no usage row that is counted; code that comes to do so has
// to bring the totals along.
const totalsTable = `CREATE TABLE usage_totals (
  scope TEXT NOT NULL CHECK (scope IN ('all','public','box','counted')), box TEXT NOT NULL,
  requests INTEGER NOT NULL DEFAULT 0, prompt_tokens INTEGER NOT NULL DEFAULT 0, completion_tokens INTEGER NOT NULL DEFAULT 0,
  images INTEGER NOT NULL DEFAULT 0, videos INTEGER NOT NULL DEFAULT 0,
  audio_seconds REAL NOT NULL DEFAULT 0, audio_rest REAL NOT NULL DEFAULT 0,
  transcribed_seconds REAL NOT NULL DEFAULT 0, transcribed_rest REAL NOT NULL DEFAULT 0,
  speech_characters INTEGER NOT NULL DEFAULT 0, equivalent_tokens INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (scope, box)) WITHOUT ROWID`

// addToTotals adds the served rows u of usage that its last condition names, which the caller appends, to
// each scope s they belong to. One statement adds a single new row and a whole ledger alike.
//
// A sum of seconds keeps in its rest column what rounding took from it, as SQLite's own TOTAL does within
// one query: the sum of the two is what TOTAL gives over the rows. Whole numbers add up exactly.
const addToTotals = `INSERT INTO usage_totals(scope,box,requests,prompt_tokens,completion_tokens,images,videos,
audio_seconds,transcribed_seconds,speech_characters,equivalent_tokens)
SELECT s.scope, u.box, 1, COALESCE(u.prompt_tokens,0), COALESCE(u.completion_tokens,0),
 CASE WHEN u.media_kind='image' THEN COALESCE(u.media_qty,0) ELSE 0 END,
 CASE WHEN u.media_kind='video' THEN COALESCE(u.media_qty,0) ELSE 0 END,
 CASE WHEN u.media_unit='second' THEN COALESCE(u.media_qty,0) ELSE 0 END,
 CASE WHEN u.media_kind='transcription' AND u.media_unit='second' THEN COALESCE(u.media_qty,0) ELSE 0 END,
 CASE WHEN u.media_unit='character' THEN COALESCE(u.media_qty,0) ELSE 0 END, COALESCE(u.equivalent_tokens,0)
FROM usage u CROSS JOIN (SELECT 'all' AS scope UNION ALL SELECT 'public' UNION ALL SELECT 'box' UNION ALL SELECT 'counted') s
LEFT JOIN boxes b ON b.name=u.box
WHERE u.status BETWEEN 200 AND 299 AND CASE s.scope WHEN 'all' THEN 1 WHEN 'public' THEN u.test=0 WHEN 'box' THEN u.ts>=b.created_at
 ELSE ` + sqlCountedRow + ` END AND `

const mergeTotals = `
ON CONFLICT(scope,box) DO UPDATE SET requests=requests+excluded.requests, prompt_tokens=prompt_tokens+excluded.prompt_tokens,
 completion_tokens=completion_tokens+excluded.completion_tokens, images=images+excluded.images, videos=videos+excluded.videos,
 audio_rest=audio_rest+(MAX(audio_seconds,excluded.audio_seconds)-(audio_seconds+excluded.audio_seconds)+MIN(audio_seconds,excluded.audio_seconds)),
 audio_seconds=audio_seconds+excluded.audio_seconds,
 transcribed_rest=transcribed_rest+(MAX(transcribed_seconds,excluded.transcribed_seconds)-(transcribed_seconds+excluded.transcribed_seconds)
  +MIN(transcribed_seconds,excluded.transcribed_seconds)),
 transcribed_seconds=transcribed_seconds+excluded.transcribed_seconds,
 speech_characters=speech_characters+excluded.speech_characters, equivalent_tokens=equivalent_tokens+excluded.equivalent_tokens`

// newBoxTotals makes the scopes that count from a box's creation afresh for the box NEW, from the name's rows
// since then: none, but for a call that ran while the name changed hands.
const newBoxTotals = `
 DELETE FROM usage_totals WHERE box=NEW.name AND scope IN ('box','counted');
 ` + addToTotals + `u.box=NEW.name AND u.ts>=NEW.created_at AND s.scope IN ('box','counted')` + mergeTotals + `;
END`

var totalsTriggers = []string{
	`CREATE TRIGGER usage_totals_add AFTER INSERT ON usage BEGIN
 ` + addToTotals + `u.rowid=NEW.rowid` + mergeTotals + `;
END`,
	`CREATE TRIGGER usage_totals_box AFTER INSERT ON boxes BEGIN` + newBoxTotals,
	// A rotated owner key keeps its row in keys, and its calls stay the box's own. One whose row is gone is
	// told by the box's row alone, so its calls count from the moment another key takes its place.
	`CREATE TRIGGER usage_totals_owner AFTER UPDATE OF owner_key_id, created_at ON boxes
WHEN NEW.created_at<>OLD.created_at OR NEW.owner_key_id<>OLD.owner_key_id
 AND NOT EXISTS (SELECT 1 FROM keys WHERE id=OLD.owner_key_id AND owner_box=NEW.name) BEGIN` + newBoxTotals,
}

// totalsCols reads a row u of usage_totals as Totals. The casts by way of REAL hold a sum past the integer
// limit at that limit, as usageSums does.
const totalsCols = `u.requests, CAST(CAST(u.prompt_tokens AS REAL) AS INTEGER), CAST(CAST(u.completion_tokens AS REAL) AS INTEGER), ` +
	`CAST(CAST(u.images AS REAL) AS INTEGER), CAST(CAST(u.videos AS REAL) AS INTEGER), ` +
	`u.audio_seconds+u.audio_rest, u.transcribed_seconds+u.transcribed_rest, ` +
	`CAST(CAST(u.speech_characters AS REAL) AS INTEGER), CAST(CAST(u.equivalent_tokens AS REAL) AS INTEGER)`

// The lifetime totals. A released name has no box row, so the scopes of a box are read beside its row.
const (
	sqlTotals = `SELECT u.box, ` + totalsCols + ` FROM usage_totals u ` + shownBox + `
AND u.scope=CASE WHEN ? THEN 'all' ELSE 'public' END ORDER BY u.requests DESC, u.box`
	sqlBoxTotals = `SELECT u.box, ` + totalsCols + ` FROM usage_totals u JOIN boxes b ON b.name=u.box WHERE u.scope='box'`
	sqlBoxTotal  = `SELECT ` + totalsCols + ` FROM usage_totals u JOIN boxes b ON b.name=u.box WHERE u.scope='box' AND u.box=?`
	// sqlHasCounted holds for a box b with a counted call.
	sqlHasCounted    = `EXISTS (SELECT 1 FROM usage_totals ut WHERE ut.scope='counted' AND ut.box=b.name)`
	sqlCountedTotals = `SELECT u.box, u.requests, CAST(CAST(u.prompt_tokens AS REAL)+CAST(u.completion_tokens AS REAL) AS INTEGER)
FROM usage_totals u JOIN boxes b ON b.name=u.box WHERE u.scope='counted'`
)

// migrateTotals makes the running totals and adds the ledger up, once: when the file holds the table and
// the triggers as they are written here, it reads no more. Otherwise it makes them all again. It runs in
// Open's transaction.
func migrateTotals(ctx context.Context, tx *sql.Tx) error {
	var have []string
	if err := scanRows(ctx, tx, scanString(&have), `SELECT sql FROM sqlite_master WHERE name LIKE 'usage\_totals%' ESCAPE '\' AND sql<>''`); err != nil {
		return err
	}
	want := append([]string{totalsTable}, totalsTriggers...)
	slices.Sort(have)
	slices.Sort(want)
	if slices.Equal(have, want) {
		return nil
	}
	_, err := tx.ExecContext(ctx, strings.Join(append([]string{
		`DROP TRIGGER IF EXISTS usage_totals_add`, `DROP TRIGGER IF EXISTS usage_totals_box`, `DROP TRIGGER IF EXISTS usage_totals_owner`,
		`DROP TABLE IF EXISTS usage_totals`, totalsTable, addToTotals + `1` + mergeTotals}, totalsTriggers...), ";\n"))
	return err
}
