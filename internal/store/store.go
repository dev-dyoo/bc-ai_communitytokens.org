// Package store is the SQLite ledger and registry.
package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db   *sql.DB
	dir  string    // the folder the database is in
	live liveShelf // the live showcase entries, as last read (entries.go)
}

const schema = `
CREATE TABLE IF NOT EXISTS invites (
  code TEXT PRIMARY KEY, note TEXT NOT NULL DEFAULT '', used_at INTEGER);
CREATE TABLE IF NOT EXISTS owner_invites (
  code TEXT PRIMARY KEY, inviter TEXT NOT NULL, inviter_since INTEGER NOT NULL,
  created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, ended_at INTEGER, used_at INTEGER, box TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS owner_invites_inviter ON owner_invites(inviter);
CREATE INDEX IF NOT EXISTS owner_invites_box ON owner_invites(box);
CREATE TABLE IF NOT EXISTS enrollments (
  code TEXT PRIMARY KEY, box TEXT NOT NULL, display_name TEXT NOT NULL DEFAULT '',
  browser_secret_hash TEXT NOT NULL DEFAULT '', redeem_secret_hash TEXT NOT NULL DEFAULT '',
  machine_json TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','redeemed','confirmed','expired')),
  expires_at INTEGER NOT NULL, box_token_hash TEXT NOT NULL DEFAULT '',
  invite TEXT NOT NULL DEFAULT '', proof TEXT NOT NULL DEFAULT '', confirm_hash TEXT NOT NULL DEFAULT '',
  confirm_tries INTEGER NOT NULL DEFAULT 0, location TEXT, referred_by TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS boxes (
  name TEXT PRIMARY KEY, display_name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
  owner_key_id TEXT NOT NULL DEFAULT '', token_hash TEXT NOT NULL DEFAULT '',
  machine_id TEXT NOT NULL DEFAULT '', card_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, disabled INTEGER NOT NULL DEFAULT 0,
  enrollment TEXT NOT NULL DEFAULT '', location TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
  referred_by TEXT NOT NULL DEFAULT '', switched_off INTEGER NOT NULL DEFAULT 0,
  health_since INTEGER NOT NULL DEFAULT 0, invites_off INTEGER NOT NULL DEFAULT 0, feature_off INTEGER NOT NULL DEFAULT 0,
  computer_id TEXT NOT NULL DEFAULT '', last_disconnect INTEGER);
CREATE TABLE IF NOT EXISTS connections (
  box TEXT NOT NULL, connected_at INTEGER NOT NULL, disconnected_at INTEGER);
CREATE TABLE IF NOT EXISTS keys (
  id TEXT PRIMARY KEY, label TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL,
  owner_box TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
  ip TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '',
  expires_at INTEGER);
CREATE TABLE IF NOT EXISTS usage (
  id TEXT PRIMARY KEY, ts INTEGER NOT NULL, box TEXT NOT NULL, key_id TEXT NOT NULL,
  model TEXT NOT NULL DEFAULT '', prompt_tokens INTEGER, completion_tokens INTEGER, ttft_ms INTEGER,
  duration_ms INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0,
  test INTEGER NOT NULL DEFAULT 0 CHECK (test IN (0,1)),
  media_kind TEXT NOT NULL DEFAULT '', media_unit TEXT NOT NULL DEFAULT '', media_qty REAL, equivalent_tokens INTEGER,
  queue_ms INTEGER, sent_ms INTEGER, first_byte_ms INTEGER, first_reasoning_ms INTEGER, first_content_ms INTEGER,
  last_byte_ms INTEGER, streamed INTEGER, agent_engine_sent_ms INTEGER, agent_engine_first_byte_ms INTEGER,
  box_fault INTEGER, abandoned INTEGER NOT NULL DEFAULT 0, work TEXT, arm TEXT, answer_begun INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS usage_box_ts ON usage(box, ts);
CREATE INDEX IF NOT EXISTS keys_hash ON keys(hash);
CREATE INDEX IF NOT EXISTS boxes_token_hash ON boxes(token_hash);
CREATE INDEX IF NOT EXISTS connections_box ON connections(box, connected_at);
CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS keys_ip ON keys(ip, created_at);
CREATE INDEX IF NOT EXISTS keys_label ON keys(label);
CREATE INDEX IF NOT EXISTS usage_ts ON usage(ts);
CREATE TABLE IF NOT EXISTS relay_failures (
  ts INTEGER NOT NULL, box TEXT NOT NULL, model TEXT NOT NULL, after_event INTEGER, work TEXT);
CREATE INDEX IF NOT EXISTS relay_failures_ts ON relay_failures(ts);
CREATE TABLE IF NOT EXISTS badge_awards (
  box TEXT NOT NULL, badge TEXT NOT NULL, awarded_at INTEGER NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('rule','admin')), note TEXT NOT NULL DEFAULT '', revoked_at INTEGER,
  PRIMARY KEY (box, badge));
CREATE TABLE IF NOT EXISTS hero_days (
  day TEXT NOT NULL, box TEXT NOT NULL, picked_at INTEGER NOT NULL, PRIMARY KEY (day, box));
CREATE INDEX IF NOT EXISTS hero_days_box ON hero_days(box, picked_at);
CREATE TABLE IF NOT EXISTS vouches (
  subject_type TEXT NOT NULL CHECK (subject_type IN ('box','key','node')),
  subject_id TEXT NOT NULL,
  voucher TEXT NOT NULL,
  vouched_at INTEGER NOT NULL,
  revoked_at INTEGER,
  PRIMARY KEY (subject_type, subject_id, voucher));
CREATE INDEX IF NOT EXISTS vouches_voucher ON vouches(voucher);
CREATE TABLE IF NOT EXISTS showcases (
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL,
  owner_box TEXT NOT NULL DEFAULT '',
  publisher TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  code_box TEXT NOT NULL DEFAULT '',
  code_model TEXT NOT NULL DEFAULT '',
  image_box TEXT NOT NULL DEFAULT '',
  image_model TEXT NOT NULL DEFAULT '',
  nodes_json TEXT NOT NULL DEFAULT '',
  item_count INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  html TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS showcases_updated ON showcases(updated_at DESC);
CREATE TABLE IF NOT EXISTS showcase_entries (
  revision TEXT PRIMARY KEY, name TEXT NOT NULL, key_id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('game','app')),
  title TEXT NOT NULL DEFAULT '', line TEXT NOT NULL DEFAULT '', address TEXT NOT NULL DEFAULT '',
  made_by TEXT NOT NULL DEFAULT '', made TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL CHECK (state IN ('waiting','live','ask','declined','removed','replaced')),
  reason TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '',
  pool INTEGER NOT NULL DEFAULT 0 CHECK (pool IN (0,1)), paid INTEGER NOT NULL DEFAULT 0 CHECK (paid IN (0,1)),
  claims_pool INTEGER NOT NULL DEFAULT 0 CHECK (claims_pool IN (0,1)),
  cover_type TEXT NOT NULL DEFAULT '', sent_at INTEGER NOT NULL, decided_at INTEGER NOT NULL DEFAULT 0,
  category TEXT NOT NULL DEFAULT '', trailer TEXT NOT NULL DEFAULT '', shop TEXT NOT NULL DEFAULT '',
  created_with TEXT NOT NULL DEFAULT '', cover BLOB);
CREATE INDEX IF NOT EXISTS showcase_entries_name ON showcase_entries(name);
CREATE INDEX IF NOT EXISTS showcase_entries_key ON showcase_entries(key_id, sent_at);
CREATE UNIQUE INDEX IF NOT EXISTS showcase_entries_waiting ON showcase_entries(name) WHERE state='waiting';
CREATE UNIQUE INDEX IF NOT EXISTS showcase_entries_live ON showcase_entries(name) WHERE state='live';
CREATE TABLE IF NOT EXISTS browser_tabs (
  id TEXT PRIMARY KEY,
  key_id TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  connected_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS mcp_counts (
  day TEXT NOT NULL,
  tool TEXT NOT NULL,
  keyed INTEGER NOT NULL CHECK (keyed IN (0,1)),
  calls INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (day, tool, keyed));
CREATE TABLE IF NOT EXISTS exec_nodes (
  name TEXT PRIMARY KEY, token_hash TEXT NOT NULL, created_at INTEGER NOT NULL,
  disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0,1)));
CREATE INDEX IF NOT EXISTS exec_nodes_token_hash ON exec_nodes(token_hash);
CREATE TABLE IF NOT EXISTS plugins (
  name TEXT PRIMARY KEY, manifest_json TEXT NOT NULL, sha256 TEXT NOT NULL,
  approved_at INTEGER NOT NULL, disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0,1)));
CREATE TABLE IF NOT EXISTS plugin_nodes (
  plugin TEXT NOT NULL, node TEXT NOT NULL, PRIMARY KEY (plugin, node));
CREATE TABLE IF NOT EXISTS tool_calls (
  id TEXT PRIMARY KEY, ts INTEGER NOT NULL, node TEXT NOT NULL DEFAULT '', tool TEXT NOT NULL,
  key_id TEXT NOT NULL, duration_ms INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL CHECK (status IN ('ok','tool_error','node_error','timeout','no_node')));
CREATE INDEX IF NOT EXISTS tool_calls_ts ON tool_calls(ts);
CREATE TABLE IF NOT EXISTS tool_refusals (
  key_id TEXT NOT NULL, step TEXT NOT NULL CHECK (step IN ('vouch','rate','schema','nsfc')),
  n INTEGER NOT NULL DEFAULT 0, last_at INTEGER NOT NULL, PRIMARY KEY (key_id, step));
CREATE TABLE IF NOT EXISTS nsfc_refusals (
  key_id TEXT NOT NULL, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS nsfc_refusals_key ON nsfc_refusals(key_id, at);
CREATE TABLE IF NOT EXISTS gateway_invites (
  code TEXT PRIMARY KEY,
  note TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  used_at INTEGER,
  gateway_id TEXT NOT NULL DEFAULT '',
  public_url TEXT NOT NULL DEFAULT '',
  approved_id TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS constellation_gateways (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  public_url TEXT NOT NULL,
  location TEXT NOT NULL DEFAULT '',
  public_key TEXT NOT NULL,
  token_hash TEXT NOT NULL,
  opt_in_dashboard INTEGER NOT NULL DEFAULT 0 CHECK (opt_in_dashboard IN (0,1)),
  open_to_members INTEGER NOT NULL DEFAULT 1 CHECK (open_to_members IN (0,1)),
  disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0,1)),
  enrolled_at INTEGER NOT NULL,
  last_heartbeat_at INTEGER,
  heartbeat_json TEXT NOT NULL DEFAULT '',
  heartbeat_sig TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS constellation_gateways_token_hash ON constellation_gateways(token_hash);
CREATE TABLE IF NOT EXISTS key_rate_limits (
  key_id TEXT PRIMARY KEY, per_minute INTEGER NOT NULL, per_day INTEGER NOT NULL,
  until INTEGER NOT NULL, set_at INTEGER NOT NULL);
`

// addedColumns are the columns added after the first schema, as (table, column, definition).
// schema makes each of them too, so a fresh database runs no ALTER TABLE: a new column goes in
// both places.
var addedColumns = [][3]string{
	{"enrollments", "invite", "TEXT NOT NULL DEFAULT ''"},          // SHA-256 of the invite the enrollment started with
	{"enrollments", "proof", "TEXT NOT NULL DEFAULT ''"},           // owner key id of the taken box whose possession it proved
	{"enrollments", "confirm_hash", "TEXT NOT NULL DEFAULT ''"},    // SHA-256 of the confirmation code redeem returned
	{"enrollments", "confirm_tries", "INTEGER NOT NULL DEFAULT 0"}, // wrong confirmation codes typed at Confirm
	{"keys", "note", "TEXT NOT NULL DEFAULT ''"},                   // the consumer's own label for the key; never shown publicly
	{"boxes", "enrollment", "TEXT NOT NULL DEFAULT ''"},            // hash of the enrollment code whose Confirm the box stands on
	{"enrollments", "location", "TEXT"},                            // the location declared at start; NULL when none was given
	{"boxes", "location", "TEXT NOT NULL DEFAULT ''"},              // the location its producer declared; "" when none
	{"boxes", "title", "TEXT NOT NULL DEFAULT ''"},                 // the player class the admin set for the leaderboard; "" when none
	{"usage", "media_kind", "TEXT NOT NULL DEFAULT ''"},            // image, video, speech, transcription, or "" for text chat
	{"usage", "media_unit", "TEXT NOT NULL DEFAULT ''"},            // image, second, character, or ""
	{"usage", "media_qty", "REAL"},                                 // factual measured media count or duration; NULL when absent
	{"usage", "equivalent_tokens", "INTEGER"},                      // disclosed equivalent token count for media rows without engine tokens
	{"enrollments", "referred_by", "TEXT NOT NULL DEFAULT ''"},     // box name of the producer who referred this enrollment; "" when none
	{"boxes", "referred_by", "TEXT NOT NULL DEFAULT ''"},           // box name of the producer who referred this box; "" when none
	{"showcases", "nodes_json", "TEXT NOT NULL DEFAULT ''"},        // JSON array of participating {box, model, role} nodes; "" for legacy rows
	{"boxes", "switched_off", "INTEGER NOT NULL DEFAULT 0"},        // 1 while the steward has the box switched off (box-off); box-on sets 0
	{"boxes", "invites_off", "INTEGER NOT NULL DEFAULT 0"},         // 1 while the steward has taken the box's right to make invites (invites-off)
	{"boxes", "feature_off", "INTEGER NOT NULL DEFAULT 0"},         // 1 while the steward has the box off the front page (feature-off); feature-on sets 0
	// What a maker chose since the showcase takes more than games and apps (entries.go).
	{"showcase_entries", "category", "TEXT NOT NULL DEFAULT ''"},     // the word of the category; "" on a row of an older gateway, whose kind has it
	{"showcase_entries", "trailer", "TEXT NOT NULL DEFAULT ''"},      // a link to a trailer or a video; "" when none
	{"showcase_entries", "shop", "TEXT NOT NULL DEFAULT ''"},         // a link to where one buys or borrows it; "" when none
	{"showcase_entries", "created_with", "TEXT NOT NULL DEFAULT ''"}, // the tools or materials, in the maker's words; "" when none
	// A relayed call's per-hop marks (Hops), for admin timings (HopTimings) and the boxes' health
	// record (BoxHealth) alone; NULL when unknown.
	{"usage", "queue_ms", "INTEGER"},                   // a slot was granted, in ms from the call's arrival
	{"usage", "sent_ms", "INTEGER"},                    // the request frame went to the agent
	{"usage", "first_byte_ms", "INTEGER"},              // the first body frame came back
	{"usage", "first_reasoning_ms", "INTEGER"},         // the first reasoning delta
	{"usage", "first_content_ms", "INTEGER"},           // the first content delta: the first answer word
	{"usage", "last_byte_ms", "INTEGER"},               // the last body frame came back
	{"usage", "streamed", "INTEGER"},                   // 1 for a server-sent event stream, 0 for one body
	{"usage", "agent_engine_sent_ms", "INTEGER"},       // the agent sent the request to the engine, in ms from its req frame
	{"usage", "agent_engine_first_byte_ms", "INTEGER"}, // the engine's first answer byte reached the agent
	{"usage", "box_fault", "INTEGER"},                  // 1 when the call failed through the box, 0 when not; NULL on older rows (health.go)
	// The rest of a box's health record (health.go), beside box_fault.
	{"usage", "abandoned", "INTEGER NOT NULL DEFAULT 0"},           // 1 when the caller left a chat after a long wait with no answer
	{"boxes", "health_since", "INTEGER NOT NULL DEFAULT 0"},        // Unix seconds of the last box-health-reset; later calls alone count
	{"usage", "work", "TEXT"},                                      // the kind of work the call asked for, by its endpoint: chat, images, speech, transcriptions or videos; NULL on older rows
	{"usage", "arm", "TEXT"},                                       // a or b: the arm of the pool's A/B test an "auto" chat belongs to, with TrialTry behind it on a failed try; NULL on every other row (trial.go)
	{"usage", "answer_begun", "INTEGER NOT NULL DEFAULT 0"},        // 1 on a row with an arm when an answer had begun: a word, a tool call or a body in one piece
	{"boxes", "last_disconnect", "INTEGER"},                        // Unix seconds when the box's connection last ended; NULL before the first (SetLastDisconnect)
	{"relay_failures", "work", "TEXT"},                             // the same for a covered failure
	{"relay_failures", "after_event", "INTEGER"},                   // the journal's newest id when the failure was noted: its place among the calls (performance.go)
	{"keys", "expires_at", "INTEGER"},                              // Unix seconds when a session key expires; NULL for permanent keys
	{"gateway_invites", "public_url", "TEXT NOT NULL DEFAULT ''"},  // the one origin the invite enrolls; "" takes the address it is used with
	{"gateway_invites", "approved_id", "TEXT NOT NULL DEFAULT ''"}, // the one gateway id the invite enrolls; "" takes the id it is used with
	{"boxes", "computer_id", "TEXT NOT NULL DEFAULT ''"},           // the hash of its computer that its agent last sent (SetBoxComputer); "" when none, and private
}

// Open opens (creating if needed) the database at path and runs migrations.
//
// busy_timeout and foreign_keys are in the DSN, so every pooled connection gets them, and so does
// the admin CLI, a second process on the same file. _txlock=immediate makes a transaction take the
// write lock at BEGIN, where busy_timeout applies, so it waits for the other process instead of
// failing when a read inside it would later upgrade to a write. secure_delete writes zeros over what
// a delete or an update drops: SQLite otherwise leaves the old bytes in the file until it needs the
// room, and a backup copies them.
//
// The migrations run in one transaction: a second process opening the database at the same moment
// waits at BEGIN and then finds every table, column and index made, and a fresh database is
// written once.
func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// One connection serialises this process's writes.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, dir: filepath.Dir(path)}, nil
}

// migrate makes the schema, adds the columns older databases lack and runs each migration, in
// one transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, schema+deskSchema+premiereSchema); err != nil {
		return err
	}
	for _, c := range addedColumns {
		if err := addColumn(ctx, tx, c[0], c[1], c[2]); err != nil {
			return err
		}
	}
	for _, m := range []func(context.Context, *sql.Tx) error{migrateEvents, migrateEventKinds, migrateEventIndexes, migrateVouchSubjects, migrateFailurePlaces} {
		if err := m(ctx, tx); err != nil {
			return err
		}
	}
	// Addresses older than the key limit's window, from before keys forgot them or left by a run
	// that stopped since its last issue: each start, the serving gateway's included, blanks them.
	if err := forgetKeyAddresses(ctx, tx, time.Now().Add(-KeyRateWindow)); err != nil {
		return err
	}
	return tx.Commit()
}

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// scanRows runs query and calls scan once for each row. The rows are closed when it returns, so
// the caller's next statement gets the connection: the pool and a transaction each hold one.
func scanRows(ctx context.Context, q querier, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// scanString returns a scan for scanRows that appends each row's one text column to out.
func scanString(out *[]string) func(*sql.Rows) error {
	return func(rows *sql.Rows) error {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		*out = append(*out, s)
		return nil
	}
}

// addColumn adds a column unless the table has it already.
func addColumn(ctx context.Context, tx *sql.Tx, table, column, def string) error {
	var have []string
	if err := scanRows(ctx, tx, scanString(&have), `SELECT name FROM pragma_table_info(?)`, table); err != nil {
		return err
	}
	if slices.Contains(have, column) {
		return nil
	}
	_, err := tx.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` `+def)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

// Disk is the space left on the database's volume and the volume's size, in bytes. It fails where the
// system gives neither.
func (s *Store) Disk() (free, size int64, err error) { return diskOf(s.dir) }

// Box is one enrolled computer. Location is the place its producer declared at enrollment, "" when none.
// ReferredBy is the box whose owner's invite or link brought this box at its first enrollment, "" when none.
// SwitchedOff is true while the gateway steward has the box switched off (admin box-off).
type Box struct {
	Name, DisplayName, Description, OwnerKeyID, TokenHash, MachineID, CardJSON string
	CreatedAt                                                                  time.Time
	Disabled                                                                   bool
	Location, Title, ReferredBy                                                string
	SwitchedOff                                                                bool
	HealthSince                                                                int64 // Unix seconds of the last box-health-reset; 0 for never
	FeatureOff                                                                 bool  // the steward took the box off the front page (admin feature-off)
	// ComputerID is the hash its agent sent of the computer it runs on (ADR 0076), "" when it sent
	// none. The stats group boxes by it, and it goes in no answer and no log.
	ComputerID string
}

// Key is a consumer key. Label is the first 6 characters after ctk_, shown in the public ledger;
// Note is the consumer's own label, never shown publicly. ExpiresAt is nil for permanent keys
// and set for expiring browser session keys.
type Key struct {
	ID, Label, Hash, OwnerBox string
	CreatedAt                 time.Time
	ExpiresAt                 *time.Time
	IP                        string
	Disabled                  bool
	Note                      string
}

// IsExpired reports whether k carries an expiry time and now is at or past it.
func (k Key) IsExpired(now time.Time) bool {
	return k.ExpiresAt != nil && !now.Before(*k.ExpiresAt)
}

// Usage is one ledger row. Token counts and TTFTMS are nil when the engine did not report them.
// MediaKind, MediaUnit and MediaQty hold factual gateway measurements on image and audio calls;
// EquivalentTokens holds the disclosed v1 equivalent only when the engine reported no tokens.
// InsertUsage writes Hops; the ledger's reads leave them out, and HopTimings reads them.
type Usage struct {
	ID               string
	TS               time.Time
	Box, KeyID       string
	Model            string
	PromptTokens     *int
	CompletionTokens *int
	TTFTMS           *int
	DurationMS       int
	Status           int
	Test             bool
	MediaKind        string
	MediaUnit        string
	MediaQty         *float64
	EquivalentTokens *int
	Hops             Hops
	BoxFault         *bool  // the call failed through the box, as the gateway judged it; for the operator alone (BoxHealth)
	Work             string // the kind of work the call asked for, a proto capability; "" when unknown; for the boxes' scores alone
	Abandoned        bool   // the caller left a chat after a long wait with no answer; for the operator alone (BoxHealth)
	Arm              string // a or b on an "auto" chat that a test of the pool's order covers, with TrialTry behind it on a failed try, else ""; for the operator alone (TrialCalls)
	AnswerBegun      bool   // on a row with an Arm, an answer had begun when the call ended; for the test's arm B alone
}

// Hops are one relayed call's per-hop timings, counts of milliseconds each nil when unknown. No
// public view reads them: admin timings does (HopTimings), and so does the health record behind
// admin box-health and the pool's order (BoxHealth). The gateway's marks count from the call's arrival on
// the gateway's clock. The agent's count from when its req frame arrived, on the agent's clock,
// so the two clocks need not agree; an agent older than these marks sends none.
type Hops struct {
	QueueMS          *int  // a slot was granted: the queue wait, with the gateway's checks before it
	SentMS           *int  // the request frame went to the agent
	FirstByteMS      *int  // the first body frame came back from the agent
	FirstReasoningMS *int  // the first reasoning delta; for one body, the first byte
	FirstContentMS   *int  // the first content delta, the first answer word; for one body, the first byte
	LastByteMS       *int  // the last body frame came back
	Streamed         *bool // the answer came as server-sent events; nil when no answer came
	// The agent's marks.
	AgentEngineSentMS      *int // it sent the request to the engine
	AgentEngineFirstByteMS *int // the engine's first answer byte reached it
}

func nullBool(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

func (s *Store) InsertBox(ctx context.Context, b Box) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO boxes(name,display_name,description,owner_key_id,token_hash,machine_id,card_json,created_at,disabled,
location,referred_by,switched_off,feature_off) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, b.Name, b.DisplayName, b.Description, b.OwnerKeyID, b.TokenHash, b.MachineID,
		b.CardJSON, b.CreatedAt.Unix(), b.Disabled, b.Location, b.ReferredBy, b.SwitchedOff, b.FeatureOff)
	return err
}

const boxCols = `name,display_name,description,owner_key_id,token_hash,machine_id,card_json,created_at,disabled,location,title,referred_by,switched_off,health_since,feature_off,computer_id`

func scanBox(row interface{ Scan(...any) error }) (Box, error) {
	var b Box
	var created int64
	err := row.Scan(&b.Name, &b.DisplayName, &b.Description, &b.OwnerKeyID, &b.TokenHash, &b.MachineID, &b.CardJSON,
		&created, &b.Disabled, &b.Location, &b.Title, &b.ReferredBy, &b.SwitchedOff, &b.HealthSince, &b.FeatureOff, &b.ComputerID)
	b.CreatedAt = time.Unix(created, 0).UTC()
	return b, err
}

func (s *Store) GetBox(ctx context.Context, name string) (Box, error) {
	return scanBox(s.db.QueryRowContext(ctx, `SELECT `+boxCols+` FROM boxes WHERE name=?`, name))
}

// BoxByTokenHash returns the box whose agent token hashes to hash, or sql.ErrNoRows.
func (s *Store) BoxByTokenHash(ctx context.Context, hash string) (Box, error) {
	var name string
	if err := s.db.QueryRowContext(ctx, `SELECT name FROM boxes WHERE token_hash=? AND token_hash<>''`, hash).Scan(&name); err != nil {
		return Box{}, err
	}
	return s.GetBox(ctx, name)
}

// SetBoxCard stores the latest card the box's agent sent.
func (s *Store) SetBoxCard(ctx context.Context, name, cardJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE boxes SET card_json=? WHERE name=?`, cardJSON, name)
	return err
}

// SetBoxComputer stores the hash of the computer the box's agent runs on, "" for none, for an agent
// that connected with the token that hashes to tokenHash. It changes no row when the box has since
// been enrolled again or released, so an agent on the old computer cannot mark the new one.
func (s *Store) SetBoxComputer(ctx context.Context, name, tokenHash, computerID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE boxes SET computer_id=? WHERE name=? AND token_hash=? AND computer_id<>?`,
		computerID, name, tokenHash, computerID)
	return err
}

// Connection is one period an agent was connected and took work; DisconnectedAt is nil while it lasts.
type Connection struct {
	Box            string
	ConnectedAt    time.Time
	DisconnectedAt *time.Time
}

// OpenConnection records an agent connecting and returns the row id for CloseConnection. When the
// box had no open connection, the journal records it going online.
func (s *Store) OpenConnection(ctx context.Context, box string, at time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	open, err := openConnections(ctx, tx, box)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO connections(box,connected_at) VALUES(?,?)`, box, at.Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if open == 0 {
		if err := insertEvent(ctx, tx, at, EventBoxOnline, box, ""); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// CloseConnection records the disconnect time of the row OpenConnection returned. When it was the
// box's last open connection, the journal records the box going offline. An agent that reconnects
// before its old connection is closed replaces it, and the box stays online throughout.
func (s *Store) CloseConnection(ctx context.Context, id int64, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var box string
	err = tx.QueryRowContext(ctx, `UPDATE connections SET disconnected_at=? WHERE rowid=? AND disconnected_at IS NULL RETURNING box`,
		at.Unix(), id).Scan(&box)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	open, err := openConnections(ctx, tx, box)
	if err != nil {
		return err
	}
	if open == 0 {
		if err := insertEvent(ctx, tx, at, EventBoxOffline, box, ""); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CloseOpenConnections closes every row still open; the gateway calls it at start, when no agent is
// connected. The journal records each of those boxes going offline once.
func (s *Store) CloseOpenConnections(ctx context.Context, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var boxes []string
	err = scanRows(ctx, tx, scanString(&boxes),
		`UPDATE connections SET disconnected_at=? WHERE disconnected_at IS NULL RETURNING box`, at.Unix())
	if err != nil {
		return err
	}
	sort.Strings(boxes)
	boxes = slices.Compact(boxes) // one event per box
	for _, box := range boxes {
		if err := insertEvent(ctx, tx, at, EventBoxOffline, box, ""); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func openConnections(ctx context.Context, tx *sql.Tx, box string) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM connections WHERE box=? AND disconnected_at IS NULL`, box).Scan(&n)
	return n, err
}

// SetLastDisconnect records that box's connection ended at at, unless a later end is on record. A
// paused box has no open row in connections, so its rows alone would show the pause.
func (s *Store) SetLastDisconnect(ctx context.Context, box string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE boxes SET last_disconnect=MAX(COALESCE(last_disconnect,0),?) WHERE name=?`, at.Unix(), box)
	return err
}

// ListConnections returns a box's connection periods oldest first.
func (s *Store) ListConnections(ctx context.Context, box string) ([]Connection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT box,connected_at,disconnected_at FROM connections WHERE box=? ORDER BY connected_at, rowid`, box)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Connection
	for rows.Next() {
		var c Connection
		var at int64
		var off sql.NullInt64
		if err := rows.Scan(&c.Box, &at, &off); err != nil {
			return nil, err
		}
		c.ConnectedAt = time.Unix(at, 0).UTC()
		if off.Valid {
			t := time.Unix(off.Int64, 0).UTC()
			c.DisconnectedAt = &t
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

const insertKeySQL = `INSERT INTO keys(id,label,hash,owner_box,created_at,ip,disabled,note,expires_at) VALUES(?,?,?,?,?,?,?,?,?)`

func nullTime(p *time.Time) any {
	if p == nil {
		return nil
	}
	return p.Unix()
}

func keyArgs(k Key) []any {
	return []any{k.ID, k.Label, k.Hash, k.OwnerBox, k.CreatedAt.Unix(), k.IP, k.Disabled, k.Note, nullTime(k.ExpiresAt)}
}

func (s *Store) InsertKey(ctx context.Context, k Key) error {
	_, err := s.db.ExecContext(ctx, insertKeySQL, keyArgs(k)...)
	return err
}

func (s *Store) GetKey(ctx context.Context, id string) (Key, error) {
	var k Key
	var created int64
	var expires sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT id,label,hash,owner_box,created_at,ip,disabled,note,expires_at FROM keys WHERE id=?`, id).
		Scan(&k.ID, &k.Label, &k.Hash, &k.OwnerBox, &created, &k.IP, &k.Disabled, &k.Note, &expires)
	k.CreatedAt = time.Unix(created, 0).UTC()
	if expires.Valid {
		t := time.Unix(expires.Int64, 0).UTC()
		k.ExpiresAt = &t
	}
	return k, err
}

// KeyByHash returns the key whose secret hashes to hash, or sql.ErrNoRows.
func (s *Store) KeyByHash(ctx context.Context, hash string) (Key, error) {
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM keys WHERE hash=?`, hash).Scan(&id); err != nil {
		return Key{}, err
	}
	return s.GetKey(ctx, id)
}

// InsertUsage writes one ledger row, and the journal records the call at the time it finished
// (its start, TS, plus DurationMS). It is the one place a row is written, and the row keeps at most
// MaxModelName characters of the model's name.
func (s *Store) InsertUsage(ctx context.Context, u Usage) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	h := u.Hops
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage(id,ts,box,key_id,model,prompt_tokens,completion_tokens,ttft_ms,duration_ms,status,test,media_kind,media_unit,media_qty,equivalent_tokens,
queue_ms,sent_ms,first_byte_ms,first_reasoning_ms,first_content_ms,last_byte_ms,streamed,agent_engine_sent_ms,agent_engine_first_byte_ms,box_fault,abandoned,work,arm,answer_begun)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?,''),?)`, u.ID, u.TS.Unix(), u.Box, u.KeyID, FirstRunes(u.Model, MaxModelName), nullInt(u.PromptTokens),
		nullInt(u.CompletionTokens), nullInt(u.TTFTMS), u.DurationMS, u.Status, u.Test,
		u.MediaKind, u.MediaUnit, nullFloat(u.MediaQty), nullInt(u.EquivalentTokens),
		nullInt(h.QueueMS), nullInt(h.SentMS), nullInt(h.FirstByteMS), nullInt(h.FirstReasoningMS), nullInt(h.FirstContentMS),
		nullInt(h.LastByteMS), nullBool(h.Streamed), nullInt(h.AgentEngineSentMS), nullInt(h.AgentEngineFirstByteMS), nullBool(u.BoxFault), u.Abandoned, u.Work, u.Arm, u.AnswerBegun); err != nil {
		return err
	}
	finished := u.TS.Add(time.Duration(u.DurationMS) * time.Millisecond)
	if err := insertEvent(ctx, tx, finished, EventCall, u.Box, u.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListUsage returns a box's usage rows oldest first.
func (s *Store) ListUsage(ctx context.Context, box string) ([]Usage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+usageCols+` FROM usage u WHERE box=? ORDER BY ts, id`, box)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Usage
	for rows.Next() {
		u, err := scanUsage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

const usageCols = `u.id,u.ts,u.box,u.key_id,u.model,u.prompt_tokens,u.completion_tokens,u.ttft_ms,u.duration_ms,u.status,u.test,u.media_kind,u.media_unit,u.media_qty,u.equivalent_tokens`

// scanUsage reads usageCols, then any extra columns into extra.
func scanUsage(rows *sql.Rows, extra ...any) (Usage, error) {
	var u Usage
	var ts int64
	var p, c, f, eq sql.NullInt64
	var mq sql.NullFloat64
	dest := append([]any{&u.ID, &ts, &u.Box, &u.KeyID, &u.Model, &p, &c, &f, &u.DurationMS, &u.Status, &u.Test,
		&u.MediaKind, &u.MediaUnit, &mq, &eq}, extra...)
	if err := rows.Scan(dest...); err != nil {
		return u, err
	}
	u.TS = time.Unix(ts, 0).UTC()
	u.PromptTokens, u.CompletionTokens, u.TTFTMS = intPtr(p), intPtr(c), intPtr(f)
	u.MediaQty, u.EquivalentTokens = floatPtr(mq), intPtr(eq)
	return u, nil
}

func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func intPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

func floatPtr(n sql.NullFloat64) *float64 {
	if !n.Valid {
		return nil
	}
	v := n.Float64
	return &v
}

// ErrNoRows is database/sql's error for a lookup that finds nothing, so that callers outside the
// store need not import database/sql.
var ErrNoRows = sql.ErrNoRows

// Errors from the enrollment and admin methods.
var (
	ErrNameTaken   = errors.New("box name is taken")
	ErrInviteUsed  = errors.New("invite already used")
	ErrStale       = errors.New("enrollment is not in the state this step needs")
	ErrBoxDisabled = errors.New("box is disabled")
	ErrKeyDisabled = errors.New("owner key is disabled")
)

// Invite is one producer invite. Code is the SHA-256 of what the admin handed out.
type Invite struct {
	Code, Note string
	UsedAt     *time.Time
}

func (s *Store) InsertInvite(ctx context.Context, code, note string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO invites(code,note) VALUES(?,?)`, code, note)
	return err
}

func (s *Store) GetInvite(ctx context.Context, code string) (Invite, error) {
	var in Invite
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT code,note,used_at FROM invites WHERE code=?`, code).Scan(&in.Code, &in.Note, &used)
	if used.Valid {
		t := time.Unix(used.Int64, 0).UTC()
		in.UsedAt = &t
	}
	return in, err
}

// Enrollment is one enrollment code. Code, the secrets, the box token, Invite and ConfirmHash are
// SHA-256 hashes. State is waiting, redeemed, confirmed or expired. Proof is the owner key id of the
// box whose owner key or box token the enrollment presented; empty when it proved nothing.
// ConfirmHash is the hash of the confirmation code redeem returned to the agent; ConfirmTries counts
// the wrong codes typed at Confirm.
// Location is the location declared at start: nil when none was given, so Confirm keeps a
// re-enrolled box's own; "" clears it.
type Enrollment struct {
	Code, Box, DisplayName              string
	BrowserSecretHash, RedeemSecretHash string
	MachineJSON, State                  string
	ExpiresAt                           time.Time
	BoxTokenHash, Invite                string
	Proof                               string
	ConfirmHash                         string
	ConfirmTries                        int
	Location                            *string
	ReferredBy                          string // the box in the link; "" with an owner's invite, which says itself who made it
}

func (s *Store) InsertEnrollment(ctx context.Context, e Enrollment) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO enrollments(code,box,display_name,browser_secret_hash,redeem_secret_hash,
machine_json,state,expires_at,box_token_hash,invite,proof,location,referred_by) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.Code, e.Box, e.DisplayName,
		e.BrowserSecretHash, e.RedeemSecretHash, e.MachineJSON, e.State, e.ExpiresAt.Unix(), e.BoxTokenHash, e.Invite, e.Proof,
		nullString(e.Location), e.ReferredBy)
	return err
}

const enrollmentCols = `code,box,display_name,browser_secret_hash,redeem_secret_hash,machine_json,state,
expires_at,box_token_hash,invite,proof,confirm_hash,confirm_tries,location,referred_by`

func scanEnrollment(row interface{ Scan(...any) error }) (Enrollment, error) {
	var e Enrollment
	var exp int64
	var loc sql.NullString
	err := row.Scan(&e.Code, &e.Box, &e.DisplayName, &e.BrowserSecretHash, &e.RedeemSecretHash, &e.MachineJSON, &e.State, &exp,
		&e.BoxTokenHash, &e.Invite, &e.Proof, &e.ConfirmHash, &e.ConfirmTries, &loc, &e.ReferredBy)
	e.ExpiresAt = time.Unix(exp, 0).UTC()
	if loc.Valid {
		e.Location = &loc.String
	}
	return e, err
}

func (s *Store) GetEnrollment(ctx context.Context, code string) (Enrollment, error) {
	return scanEnrollment(s.db.QueryRowContext(ctx, `SELECT `+enrollmentCols+` FROM enrollments WHERE code=?`, code))
}

// ConfirmedEnrollments returns the enrollments for the name box that reached Confirm, oldest first,
// those of a released name's earlier boxes included. Confirm sets a confirmed enrollment's
// ExpiresAt to the end of its box token window.
func (s *Store) ConfirmedEnrollments(ctx context.Context, box string) ([]Enrollment, error) {
	var out []Enrollment
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		e, err := scanEnrollment(rows)
		out = append(out, e)
		return err
	}, `SELECT `+enrollmentCols+` FROM enrollments WHERE box=? AND state='confirmed' ORDER BY expires_at, rowid`, box)
	return out, err
}

func nullString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

// changed returns ErrStale when an update matched no row.
func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrStale
	}
	return nil
}

// RedeemEnrollment moves a waiting, unexpired enrollment to redeemed with the machine that redeemed
// it, the hash of its confirmation code and the proof of possession it holds by now. ErrStale otherwise.
func (s *Store) RedeemEnrollment(ctx context.Context, code, redeemSecretHash, confirmHash, machineJSON, proof string, now time.Time) error {
	return changed(s.db.ExecContext(ctx, `UPDATE enrollments SET state='redeemed', redeem_secret_hash=?, confirm_hash=?,
machine_json=?, proof=? WHERE code=? AND state='waiting' AND expires_at>?`, redeemSecretHash, confirmHash, machineJSON,
		proof, code, now.Unix()))
}

// FailConfirm counts one wrong confirmation code against a redeemed enrollment, in one statement,
// and expires the enrollment at the max-th. It reports whether the enrollment is now expired.
// ErrStale when the enrollment is no longer redeemed.
func (s *Store) FailConfirm(ctx context.Context, code string, max int) (bool, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `UPDATE enrollments SET confirm_tries=confirm_tries+1,
state=CASE WHEN confirm_tries+1>=? THEN 'expired' ELSE state END
WHERE code=? AND state='redeemed' RETURNING state`, max, code).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrStale
	}
	return state == "expired", err
}

// ExpireEnrollment marks a waiting or redeemed enrollment expired once its time has passed.
func (s *Store) ExpireEnrollment(ctx context.Context, code string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE enrollments SET state='expired' WHERE code=? AND state IN ('waiting','redeemed')
AND expires_at<=?`, code, now.Unix())
	return err
}

// PruneEnrollments forgets what enrollments that ended by before said of a computer. One that brought
// no box goes whole. A confirmed one keeps its row, on which the box may stand, and of the card its
// hardware, from which the badges read the day it joined; the box holds a card of its own.
func (s *Store) PruneEnrollments(ctx context.Context, before time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM enrollments WHERE expires_at<=? AND state<>'confirmed'`, before.Unix()); err != nil {
		return err
	}
	// CASE reads json_type after json_valid said yes, where AND promises no order.
	if _, err := tx.ExecContext(ctx, `UPDATE enrollments SET machine_json=json_object('Hardware', json_extract(machine_json,'$.Hardware'))
WHERE expires_at<=? AND state='confirmed' AND CASE WHEN json_valid(machine_json) THEN json_type(machine_json,'$.Hostname') IS NOT NULL ELSE 0 END`,
		before.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// Confirm is what ConfirmEnrollment writes.
type Confirm struct {
	Code       string    // the enrollment code's hash
	MachineID  string    // of the machine that redeemed it; informational
	OwnerKey   Key       // a new owner key, used only when the box needs one
	TokenUntil time.Time // the agent can collect its box token until then
	Now        time.Time
}

// ConfirmEnrollment, in one transaction, uses the enrollment's invite (when one was supplied) and
// marks the enrollment confirmed. For a free name an invite is required and it creates the box
// with c.OwnerKey as its owner key. For a taken name the enrollment must have proved possession of
// that same box (its Proof is the box's owner key id); the box keeps its created time, usage and
// owner key unchanged, takes the new card, and its token is cleared until the agent collects a new
// one. Its computer's hash is cleared too, until that agent sends its own. An uninvited
// re-enrollment (empty invite) requires an existing, enabled box whose owner key is enabled and
// matches Proof. An owner's invite makes a new box, which it refers to the box that
// made it whatever the enrollment says; for a taken name it counts as none and stays open. Either
// way the box records the enrollment, so only this enrollment's agent collects the next token. An
// empty display name keeps the box's own, or on a new box is the box name. The enrollment's location
// replaces the box's; a nil one keeps it (none on a new box). It returns the owner key id and
// whether c.OwnerKey was issued.
// Errors: ErrStale (not redeemed, or expired), ErrInviteUsed, ErrInviteEnded, ErrInvitesOff,
// ErrInvitesToday, ErrNameTaken (no proof for this box), ErrBoxDisabled, ErrKeyDisabled.
func (s *Store) ConfirmEnrollment(ctx context.Context, c Confirm) (string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()
	var box, display, machine, invite, state, proof, referredBy string
	var exp int64
	var loc sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT box,display_name,machine_json,invite,state,expires_at,proof,location,referred_by FROM enrollments WHERE code=?`,
		c.Code).Scan(&box, &display, &machine, &invite, &state, &exp, &proof, &loc, &referredBy)
	if err != nil {
		return "", false, err
	}
	if state != "redeemed" || exp <= c.Now.Unix() {
		return "", false, ErrStale
	}
	var inviter string // the box whose owner made the invite; "" for the steward's
	if invite != "" {
		if inviter, err = inviterOf(ctx, tx, invite, c.Now); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	if invite != "" && inviter == "" {
		if err := changed(tx.ExecContext(ctx, `UPDATE invites SET used_at=? WHERE code=? AND used_at IS NULL`, c.Now.Unix(), invite)); err != nil {
			if errors.Is(err, ErrStale) {
				return "", false, ErrInviteUsed
			}
			return "", false, err
		}
	}
	k := c.OwnerKey
	k.OwnerBox = box
	var ownerID string
	var boxDisabled bool
	err = tx.QueryRowContext(ctx, `SELECT owner_key_id, disabled FROM boxes WHERE name=?`, box).Scan(&ownerID, &boxDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		if invite == "" {
			return "", false, ErrNameTaken
		}
		if _, err := tx.ExecContext(ctx, insertKeySQL, keyArgs(k)...); err != nil {
			return "", false, err
		}
		if display == "" {
			display = box
		}
		ref := inviter
		if inviter != "" {
			if err := useOwnerInvite(ctx, tx, invite, box, c.Now); err != nil {
				return "", false, err
			}
		} else if referredBy != "" && referredBy != box {
			var disabled bool
			rerr := tx.QueryRowContext(ctx, `SELECT disabled FROM boxes WHERE name=?`, referredBy).Scan(&disabled)
			if rerr == nil && !disabled {
				ref = referredBy
			} else if rerr != nil && !errors.Is(rerr, sql.ErrNoRows) {
				return "", false, rerr
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO boxes(name,display_name,owner_key_id,machine_id,card_json,created_at,enrollment,location,referred_by)
VALUES(?,?,?,?,?,?,?,?,?)`, box, display, k.ID, c.MachineID, machine, c.Now.Unix(), c.Code, loc.String, ref); err != nil {
			return "", false, err
		}
		if err := markConfirmed(ctx, tx, c); err != nil {
			return "", false, err
		}
		return k.ID, true, tx.Commit()
	}
	if err != nil {
		return "", false, err
	}
	invited := invite != "" && inviter == ""
	if !invited && boxDisabled {
		return "", false, ErrBoxDisabled
	}
	if proof == "" || proof != ownerID {
		return "", false, ErrNameTaken
	}
	issued := false
	var keyDisabled bool
	if err := tx.QueryRowContext(ctx, `SELECT disabled FROM keys WHERE id=?`, ownerID).Scan(&keyDisabled); errors.Is(err, sql.ErrNoRows) {
		if !invited {
			return "", false, ErrKeyDisabled
		}
		if _, err := tx.ExecContext(ctx, insertKeySQL, keyArgs(k)...); err != nil { // the owner key row is missing: issue one
			return "", false, err
		}
		ownerID, issued = k.ID, true
	} else if err != nil {
		return "", false, err
	} else if !invited && keyDisabled {
		return "", false, ErrKeyDisabled
	}
	if _, err := tx.ExecContext(ctx, `UPDATE boxes SET display_name=CASE WHEN ?='' THEN display_name ELSE ? END, card_json=?,
machine_id=?, computer_id='', owner_key_id=?, token_hash='', enrollment=?, location=COALESCE(?,location) WHERE name=?`, display, display,
		machine, c.MachineID, ownerID, c.Code, loc, box); err != nil {
		return "", false, err
	}
	if err := markConfirmed(ctx, tx, c); err != nil {
		return "", false, err
	}
	return ownerID, issued, tx.Commit()
}

func markConfirmed(ctx context.Context, tx *sql.Tx, c Confirm) error {
	return changed(tx.ExecContext(ctx, `UPDATE enrollments SET state='confirmed', expires_at=? WHERE code=? AND state='redeemed'`,
		c.TokenUntil.Unix(), c.Code))
}

// IssueBoxToken stores the hash of the box token for a confirmed enrollment, once, before the
// enrollment's token window ends, and returns the box. The box must still stand on that
// enrollment's Confirm, so an earlier Confirm never replaces the token of the machine serving the
// name now. ErrStale when the token was collected already or the window has passed;
// sql.ErrNoRows when the box was released or enrolled again since.
func (s *Store) IssueBoxToken(ctx context.Context, code, tokenHash string, now time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var box string
	err = tx.QueryRowContext(ctx, `SELECT box FROM enrollments WHERE code=? AND state='confirmed' AND box_token_hash='' AND expires_at>?`,
		code, now.Unix()).Scan(&box)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrStale
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE enrollments SET box_token_hash=? WHERE code=?`, tokenHash, code); err != nil {
		return "", err
	}
	if err := changed(tx.ExecContext(ctx, `UPDATE boxes SET token_hash=? WHERE name=? AND enrollment=?`, tokenHash, box, code)); err != nil {
		if errors.Is(err, ErrStale) {
			return "", sql.ErrNoRows
		}
		return "", err
	}
	return box, tx.Commit()
}

// KeyRateWindow is the time the per-address key limit counts back over, and so the time a key
// keeps the address it was requested from: past it, nothing reads the address, and it is blanked.
const KeyRateWindow = time.Hour

// execer is a *sql.DB or a *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// forgetKeyAddresses blanks the address of every key created at or before before.
func forgetKeyAddresses(ctx context.Context, q execer, before time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE keys SET ip='' WHERE ip<>'' AND created_at<=?`, before.Unix())
	return err
}

// InsertKeyLimited inserts the consumer key k unless max consumer keys came from k.IP after since.
// The count and the insert are one statement, so two requests cannot both pass the count. The
// journal records an inserted key as issued, with neither its id nor its label. Inserted or not,
// every key created at or before since loses its address, which the limit no longer counts. It
// reports whether k was inserted.
func (s *Store) InsertKeyLimited(ctx context.Context, k Key, since time.Time, max int) (bool, error) {
	ok, _, err := s.InsertKeyLimitedRetry(ctx, k, since, max)
	return ok, err
}

// InsertKeyLimitedRetry behaves like InsertKeyLimited and, when the limit refuses k, also returns
// the earliest UTC time a key from k.IP leaves the current window so another key can be issued.
func (s *Store) InsertKeyLimitedRetry(ctx context.Context, k Key, since time.Time, max int) (bool, time.Time, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := forgetKeyAddresses(ctx, tx, since); err != nil {
		return false, time.Time{}, err
	}
	args := append(keyArgs(k), k.IP, since.Unix(), max)
	res, err := tx.ExecContext(ctx, `INSERT INTO keys(id,label,hash,owner_box,created_at,ip,disabled,note,expires_at)
SELECT ?,?,?,?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM keys WHERE ip=? AND owner_box='' AND created_at>?) < ?`, args...)
	if err := changed(res, err); err != nil {
		if errors.Is(err, ErrStale) {
			var oldestUnix int64
			offset := max - 1
			if offset < 0 {
				offset = 0
			}
			qerr := tx.QueryRowContext(ctx,
				`SELECT created_at FROM keys WHERE ip=? AND owner_box='' AND created_at>? ORDER BY created_at DESC LIMIT 1 OFFSET ?`,
				k.IP, since.Unix(), offset).Scan(&oldestUnix)
			var retryAt time.Time
			if qerr == nil {
				retryAt = time.Unix(oldestUnix, 0).UTC().Add(KeyRateWindow)
			} else if !errors.Is(qerr, sql.ErrNoRows) {
				return false, time.Time{}, qerr
			}
			return false, retryAt, tx.Commit() // the addresses blanked above stay blank
		}
		return false, time.Time{}, err
	}
	if err := insertEvent(ctx, tx, k.CreatedAt, EventKeyIssued, "", ""); err != nil {
		return false, time.Time{}, err
	}
	return true, time.Time{}, tx.Commit()
}

// DisableKey disables the key KeyByRef finds for ref.
func (s *Store) DisableKey(ctx context.Context, ref string) (Key, error) {
	k, err := s.KeyByRef(ctx, ref)
	if err != nil {
		return Key{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE keys SET disabled=1 WHERE id=?`, k.ID); err != nil {
		return Key{}, err
	}
	k.Disabled = true
	return k, nil
}

// DisableBox disables a box: its agent is turned away, its card, ledger rows and activity are
// hidden, and its open invites end. sql.ErrNoRows if unknown.
func (s *Store) DisableBox(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := noRows(tx.ExecContext(ctx, `UPDATE boxes SET disabled=1 WHERE name=?`, name)); err != nil {
		return err
	}
	if err := endInvites(ctx, tx, name, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// SetBoxSwitchedOff records whether the gateway steward has the box switched off. Its row, card
// and ledger rows stay either way. sql.ErrNoRows if unknown.
func (s *Store) SetBoxSwitchedOff(ctx context.Context, name string, off bool) error {
	return noRows(s.db.ExecContext(ctx, `UPDATE boxes SET switched_off=? WHERE name=?`, off, name))
}

// SetBoxTitle sets the player class the leaderboard shows for a box in place of its badge's; ""
// clears it. sql.ErrNoRows if unknown.
func (s *Store) SetBoxTitle(ctx context.Context, name, title string) error {
	err := changed(s.db.ExecContext(ctx, `UPDATE boxes SET title=? WHERE name=?`, title, name))
	if errors.Is(err, ErrStale) {
		return sql.ErrNoRows
	}
	return err
}

// UpdateBoxProfile updates the declared display_name, location, and/or description of an enabled
// box without touching its token, owner key, badges, ledger, or vouches. Nil fields stay as they
// are. Returns ErrNoRows if the box is unknown or disabled.
func (s *Store) UpdateBoxProfile(ctx context.Context, name string, displayName, location, description *string) (Box, error) {
	b, err := s.GetBox(ctx, name)
	if err != nil {
		return Box{}, err
	}
	if b.Disabled {
		return Box{}, sql.ErrNoRows
	}
	if displayName != nil {
		b.DisplayName = *displayName
	}
	if location != nil {
		b.Location = *location
	}
	if description != nil {
		b.Description = *description
	}
	err = changed(s.db.ExecContext(ctx,
		`UPDATE boxes SET display_name=?, location=?, description=? WHERE name=? AND disabled=0`,
		b.DisplayName, b.Location, b.Description, name))
	if errors.Is(err, ErrStale) {
		return Box{}, sql.ErrNoRows
	}
	return b, err
}

// CountedTotal is what a box's counted calls served: how many, and the tokens their engines
// reported (prompt plus completion).
type CountedTotal struct {
	Calls  int
	Tokens int64
}

// CountedTotals returns CountedTotal for every box with a counted call, as CountedPage counts
// them: served (2xx), not test rows, made with a key other than the box's own owner key, and made
// since the box was created.
func (s *Store) CountedTotals(ctx context.Context) (map[string]CountedTotal, error) {
	out := map[string]CountedTotal{}
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var box string
		var t CountedTotal
		if err := rows.Scan(&box, &t.Calls, &t.Tokens); err != nil {
			return err
		}
		out[box] = t
		return nil
	}, `SELECT e.box, COUNT(*), CAST(TOTAL(u.prompt_tokens)+TOTAL(u.completion_tokens) AS INTEGER) `+sqlCountedEveryBox+` GROUP BY e.box`)
	return out, err
}

// RotateOwnerKey replaces an active box's owner key in one transaction: inserts the new owner key,
// disables every previous owner key of the box (keeping owner_box set so historical self-calls stay
// excluded from consumer totals and consumer key counts), points boxes.owner_key_id at the new key,
// ends the box's open invites, and expires any unconfirmed enrollment proven with the old owner key. Badges, box token, ledger
// rows and vouches given stay intact. Returns sql.ErrNoRows if unknown or ErrBoxDisabled if disabled.
func (s *Store) RotateOwnerKey(ctx context.Context, name string, k Key) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var oldKeyID string
	var disabled bool
	if err := tx.QueryRowContext(ctx, `SELECT owner_key_id, disabled FROM boxes WHERE name=?`, name).Scan(&oldKeyID, &disabled); err != nil {
		return "", err
	}
	if disabled {
		return "", ErrBoxDisabled
	}
	k.OwnerBox = name
	k.Disabled = false
	if _, err := tx.ExecContext(ctx, insertKeySQL, keyArgs(k)...); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE keys SET disabled=1 WHERE owner_box=? AND id<>?`, name, k.ID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE boxes SET owner_key_id=? WHERE name=?`, k.ID, name); err != nil {
		return "", err
	}
	if oldKeyID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE enrollments SET state='expired' WHERE box=? AND proof=? AND state IN ('waiting','redeemed')`,
			name, oldKeyID); err != nil {
			return "", err
		}
	}
	if err := endInvites(ctx, tx, name, k.CreatedAt); err != nil { // whoever had the old key may have made some
		return "", err
	}
	return oldKeyID, tx.Commit()
}

// ReleaseBox deletes a box and its token so the name can be enrolled again. Its usage rows stay in
// the ledger; its owner key loses owner priority and its connection history goes, with its online
// and offline events; its badge awards go, revoked ones included, with their events, and so do its days
// as hero. Every open
// enrollment for the name expires: waiting, redeemed, and confirmed with its token uncollected. Its
// open invites end, and the name's next holder has none of them. Its published showcases stay as they
// are and move to its owner key, an ordinary key from here on, so the next holder of the name cannot
// change them.
// sql.ErrNoRows if unknown.
func (s *Store) ReleaseBox(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := releaseBox(ctx, tx, name); err != nil {
		return err
	}
	return tx.Commit()
}

// LeaveBox is ReleaseBox for a producer who proved the box's owner key and box token. In the
// transaction that deletes the box it checks that the box still has the key ownerKeyID and the token
// that hashes to tokenHash, and that neither the box nor the key is disabled, so a re-enrollment that
// lands after the proof keeps its box. sql.ErrNoRows when any of that no longer holds.
func (s *Store) LeaveBox(ctx context.Context, name, ownerKeyID, tokenHash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM boxes b JOIN keys k ON k.id=b.owner_key_id
WHERE b.name=? AND b.owner_key_id=? AND b.token_hash=? AND b.token_hash<>'' AND b.disabled=0 AND k.disabled=0)`,
		name, ownerKeyID, tokenHash).Scan(&held); err != nil {
		return err
	}
	if !held {
		return sql.ErrNoRows
	}
	if err := releaseBox(ctx, tx, name); err != nil {
		return err
	}
	return tx.Commit()
}

// BoxLeft reports whether no box is called name now and tokenHash is the hash of a token that a box
// of that name once had: a box that left, or that the operator released.
func (s *Store) BoxLeft(ctx context.Context, name, tokenHash string) (bool, error) {
	var left bool
	err := s.db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM boxes WHERE name=?)
AND EXISTS(SELECT 1 FROM enrollments WHERE box=? AND box_token_hash=? AND box_token_hash<>'')`, name, name, tokenHash).Scan(&left)
	return left, err
}

// releaseBox does ReleaseBox's work in tx.
func releaseBox(ctx context.Context, tx *sql.Tx, name string) error {
	// Ahead of the box's row, which holds the owner key.
	if _, err := tx.ExecContext(ctx, `UPDATE showcases SET owner_box='',
owner_id=COALESCE((SELECT ? || owner_key_id FROM boxes WHERE name=? AND owner_key_id<>''), ?) WHERE owner_id=?`,
		ShowcaseOwnerKey, name, showcaseOwnerReleased+name, ShowcaseOwnerBox+name); err != nil {
		return err
	}
	if err := changed(tx.ExecContext(ctx, `DELETE FROM boxes WHERE name=?`, name)); err != nil {
		if errors.Is(err, ErrStale) {
			return sql.ErrNoRows
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE keys SET owner_box='' WHERE owner_box=?`, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM connections WHERE box=?`, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM badge_awards WHERE box=?`, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM hero_days WHERE box=?`, name); err != nil { // the name's next holder has had no turn
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE box=? AND kind IN (?,?,?)`, name, EventBoxOnline, EventBoxOffline,
		EventBadgeAwarded); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE enrollments SET state='expired' WHERE box=? AND (state IN ('waiting','redeemed')
OR (state='confirmed' AND box_token_hash=''))`, name); err != nil {
		return err
	}
	if err := endInvites(ctx, tx, name, time.Now()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE vouches SET revoked_at=? WHERE revoked_at IS NULL AND ((subject_type=? AND subject_id=?) OR voucher=?)`,
		time.Now().UTC().Unix(), VouchSubjectBox, name, name)
	return err
}

const sqlSetSetting = `INSERT INTO settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`

func (s *Store) SetSetting(ctx context.Context, name, value string) error {
	_, err := s.db.ExecContext(ctx, sqlSetSetting, name, value)
	return err
}

// SetSettings sets all the settings in values, or none of them when one cannot be written.
func (s *Store) SetSettings(ctx context.Context, values map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for name, value := range values {
		if _, err := tx.ExecContext(ctx, sqlSetSetting, name, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SettingPair returns two settings as they stood at one moment, "" for one that was never set.
func (s *Store) SettingPair(ctx context.Context, one, two string) (v1, v2 string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM settings WHERE name=?),''), COALESCE((SELECT value FROM settings WHERE name=?),'')`,
		one, two).Scan(&v1, &v2)
	return v1, v2, err
}

// SwapSetting sets a setting to value when it still holds was, "" for one that was never set. done is
// false when another writer came first; the setting is then as that writer left it.
func (s *Store) SwapSetting(ctx context.Context, name, was, value string) (done bool, err error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value WHERE settings.value=?`,
		name, value, was)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Setting returns a setting's value, "" when it was never set.
func (s *Store) Setting(ctx context.Context, name string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name=?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// ListBoxes returns every box by name.
func (s *Store) ListBoxes(ctx context.Context) ([]Box, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+boxCols+` FROM boxes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Box
	for rows.Next() {
		b, err := scanBox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Totals counts a box's served requests (status 2xx), engine-reported tokens, media units
// (images, videos, audio seconds, the transcription share of those seconds, and the characters of
// speech whose audio length the gateway cannot read), and disclosed equivalent tokens for media rows.
type Totals struct {
	Box                            string
	Requests                       int
	PromptTokens, CompletionTokens int64
	Images                         int64
	Videos                         int64
	AudioSeconds                   float64
	TranscribedSeconds             float64
	SpeechCharacters               int64
	EquivalentTokens               int64
}

// BoxTotals returns each box's totals since the box was created, so a released name's history
// does not show on the card of the box that takes the name next.
func (s *Store) BoxTotals(ctx context.Context) (map[string]Totals, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.box, COUNT(*), `+usageSums+`
FROM usage u JOIN boxes b ON b.name=u.box WHERE u.status BETWEEN 200 AND 299 AND u.ts>=b.created_at GROUP BY u.box`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Totals{}
	for rows.Next() {
		var t Totals
		if err := rows.Scan(&t.Box, &t.Requests, &t.PromptTokens, &t.CompletionTokens, &t.Images, &t.Videos, &t.AudioSeconds, &t.TranscribedSeconds, &t.SpeechCharacters, &t.EquivalentTokens); err != nil {
			return nil, err
		}
		out[t.Box] = t
	}
	return out, rows.Err()
}

// LedgerTotals returns totals per box name over the whole ledger, most requests first. Disabled
// boxes are left out, as the activity feed leaves them out, and test boxes unless includeTest. A
// released name's rows stay under its name.
func (s *Store) LedgerTotals(ctx context.Context, includeTest bool) ([]Totals, error) {
	return s.totals(ctx, sqlTotals, includeTest)
}

// LedgerTotalsSince is LedgerTotals over the rows of calls that arrived at or after since; the
// usage_ts index finds them.
func (s *Store) LedgerTotalsSince(ctx context.Context, since time.Time, includeTest bool) ([]Totals, error) {
	return s.totals(ctx, sqlTotalsSince, since.Unix(), includeTest)
}

// usageSums sums a group's prompt/completion tokens, measured media units and equivalent tokens
// (table alias u). TOTAL adds in floating point and never fails, where SUM over integers fails the
// whole query once a sum passes the integer limit; CAST holds the result at that limit.
const usageSums = `CAST(TOTAL(u.prompt_tokens) AS INTEGER), CAST(TOTAL(u.completion_tokens) AS INTEGER), ` +
	`CAST(TOTAL(CASE WHEN u.media_kind='image' THEN u.media_qty ELSE 0 END) AS INTEGER), ` +
	`CAST(TOTAL(CASE WHEN u.media_kind='video' THEN u.media_qty ELSE 0 END) AS INTEGER), ` +
	`TOTAL(CASE WHEN u.media_unit='second' THEN u.media_qty ELSE 0 END), ` +
	`TOTAL(CASE WHEN u.media_kind='transcription' AND u.media_unit='second' THEN u.media_qty ELSE 0 END), ` +
	`CAST(TOTAL(CASE WHEN u.media_unit='character' THEN u.media_qty ELSE 0 END) AS INTEGER), ` +
	`CAST(TOTAL(u.equivalent_tokens) AS INTEGER)`

// shownBox keeps the usage rows (alias u) of boxes that are not disabled: a released name has no
// box row, and its rows stay.
const shownBox = `LEFT JOIN boxes b ON b.name=u.box WHERE COALESCE(b.disabled,0)=0`

const (
	sqlTotals = `SELECT u.box, COUNT(*), ` + usageSums + `
FROM usage u ` + shownBox + ` AND u.status BETWEEN 200 AND 299 AND (u.test=0 OR ?) GROUP BY u.box
ORDER BY COUNT(*) DESC, u.box`
	// INDEXED BY: left to itself the planner reads every row through usage_box_ts, which saves the
	// GROUP BY a sort, rather than searching usage_ts for today's rows.
	sqlTotalsSince = `SELECT u.box, COUNT(*), ` + usageSums + `
FROM usage u INDEXED BY usage_ts ` + shownBox + ` AND u.ts>=? AND u.status BETWEEN 200 AND 299 AND (u.test=0 OR ?)
GROUP BY u.box ORDER BY COUNT(*) DESC, u.box`
)

func (s *Store) totals(ctx context.Context, query string, args ...any) ([]Totals, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Totals
	for rows.Next() {
		var t Totals
		if err := rows.Scan(&t.Box, &t.Requests, &t.PromptTokens, &t.CompletionTokens, &t.Images, &t.Videos, &t.AudioSeconds, &t.TranscribedSeconds, &t.SpeechCharacters, &t.EquivalentTokens); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// LedgerRow is a usage row with its key's public label.
type LedgerRow struct {
	Usage
	KeyLabel string
}

// LedgerRows returns the newest limit rows. Rows of disabled boxes are left out, and test rows
// unless includeTest.
func (s *Store) LedgerRows(ctx context.Context, limit int, includeTest bool) ([]LedgerRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+usageCols+`, COALESCE(k.label,'') FROM usage u LEFT JOIN keys k ON k.id=u.key_id
`+shownBox+` AND (u.test=0 OR ?) ORDER BY u.ts DESC, u.rowid DESC LIMIT ?`, includeTest, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LedgerRow
	for rows.Next() {
		var r LedgerRow
		if r.Usage, err = scanUsage(rows, &r.KeyLabel); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BoxTotal is BoxTotals for one box: its served rows since it was created, found by usage_box_ts.
func (s *Store) BoxTotal(ctx context.Context, name string) (Totals, error) {
	t := Totals{Box: name}
	err := s.db.QueryRowContext(ctx, sqlBoxTotal, name).Scan(&t.Requests, &t.PromptTokens, &t.CompletionTokens, &t.Images, &t.Videos, &t.AudioSeconds, &t.TranscribedSeconds, &t.SpeechCharacters, &t.EquivalentTokens)
	return t, err
}

// BoxConnStats is ConnectionStats for one box, found by connections_box.
func (s *Store) BoxConnStats(ctx context.Context, name string, now time.Time) (ConnStats, error) {
	var secs int64
	var last sql.NullInt64
	if err := s.db.QueryRowContext(ctx, sqlBoxConnStats, now.Unix(), name).Scan(&secs, &last); err != nil {
		return ConnStats{}, err
	}
	cs := ConnStats{Online: time.Duration(secs) * time.Second}
	if last.Valid {
		t := time.Unix(last.Int64, 0).UTC()
		cs.Disconnected = &t
	}
	return cs, nil
}

const (
	sqlBoxTotal = `SELECT COUNT(*), ` + usageSums + `
FROM usage u JOIN boxes b ON b.name=u.box WHERE u.box=? AND u.status BETWEEN 200 AND 299 AND u.ts>=b.created_at`
	sqlBoxConnStats = `SELECT COALESCE(SUM(COALESCE(disconnected_at, ?1) - connected_at),0),
 NULLIF(MAX(COALESCE(MAX(disconnected_at),0), COALESCE((SELECT last_disconnect FROM boxes WHERE name=?2),0)),0)
FROM connections WHERE box=?2`
)

// ConnectedBoxes names the boxes with an open connection.
func (s *Store) ConnectedBoxes(ctx context.Context) (map[string]bool, error) {
	var names []string
	if err := scanRows(ctx, s.db, scanString(&names), `SELECT DISTINCT box FROM connections WHERE disconnected_at IS NULL`); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}

// ConnStats sums a box's connection history.
type ConnStats struct {
	Online       time.Duration // time connected and serving, an open row counted to now
	Disconnected *time.Time    // the last disconnect, by the rows or SetLastDisconnect; nil if none
}

// ConnectionStats returns ConnStats for every box that has connection rows or has disconnected.
func (s *Store) ConnectionStats(ctx context.Context, now time.Time) (map[string]ConnStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT box, SUM(secs), MAX(ended) FROM (
 SELECT box, COALESCE(disconnected_at, ?) - connected_at AS secs, disconnected_at AS ended FROM connections
 UNION ALL SELECT name, 0, last_disconnect FROM boxes WHERE last_disconnect IS NOT NULL) GROUP BY box`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]ConnStats{}
	for rows.Next() {
		var box string
		var secs int64
		var last sql.NullInt64
		if err := rows.Scan(&box, &secs, &last); err != nil {
			return nil, err
		}
		cs := ConnStats{Online: time.Duration(secs) * time.Second}
		if last.Valid {
			t := time.Unix(last.Int64, 0).UTC()
			cs.Disconnected = &t
		}
		out[box] = cs
	}
	return out, rows.Err()
}

// The activity journal. Every row records one thing that happened, in the order it happened, so
// a reader can page by id and miss nothing: the ids rise in commit order, and a reader that saw id
// N has seen every id below it. Its rows come from the connections, usage and keys tables, written
// in the same transaction as the row they record:
//
//   - box_online when a box with no open connection opens one (connections.connected_at)
//   - box_offline when a box's last open connection closes (connections.disconnected_at)
//   - call for every usage row, at the time the call finished: its start plus duration_ms, to the
//     millisecond (usage.ts keeps the start in whole seconds); ref is the usage row's id, and the
//     call's figures are read from that row. The badge rules count calls by this time
//   - key_issued for every consumer key (keys.created_at), with neither its id nor its label; it
//     is counted (keys issued today) and never served: Activity leaves it out
//   - badge_awarded for every badge award (badge_awards.awarded_at), and again when an admin
//     award restores a revoked one; ref is the badge id. Its time is when the badge's rule was
//     first met, which can be long before the row is written, so its place in id order can come
//     after events with later times. A revoke deletes it; Activity serves it under the window
//     box_online and box_offline keep, so the awards a first start finds in old records stay out
//
// An agent that reconnects before the gateway has closed its old connection replaces it, and the
// box stays online throughout, as the hub shows it; so neither event is recorded for that.
const (
	EventBoxOnline    = "box_online"
	EventBoxOffline   = "box_offline"
	EventCall         = "call"
	EventKeyIssued    = "key_issued"
	EventBadgeAwarded = "badge_awarded"
)

// eventsTable makes the journal; its CHECK lists every kind above.
const eventsTable = `CREATE TABLE events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('box_online','box_offline','call','key_issued','badge_awarded')),
  box TEXT NOT NULL DEFAULT '', ref TEXT NOT NULL DEFAULT '')`

// eventsIndexes are the journal's indexes: events_kind_ts finds the events of a kind by time, and
// events_box_kind_ts one box's events of a kind by time, as the badge rules read its calls.
var eventsIndexes = []string{
	`CREATE INDEX IF NOT EXISTS events_kind_ts ON events(kind, ts)`,
	`CREATE INDEX IF NOT EXISTS events_box_kind_ts ON events(box, kind, ts)`,
}

// migrateEvents creates the journal once and fills it from the rows the database already holds;
// migrateEventIndexes then makes its indexes. It runs in Open's transaction.
func migrateEvents(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='events'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, eventsTable); err != nil {
		return err
	}
	if err := backfillEvents(ctx, tx); err != nil {
		return err
	}
	return nil
}

// migrateEventKinds rebuilds a journal whose CHECK predates badge_awarded with eventsTable's.
// SQLite changes a CHECK only by making the table again, so the rows move to a new table with
// their ids, and the AUTOINCREMENT counter keeps the highest id ever given: a reader whose cursor
// passed ids that release-name deleted still sees every new event. Dropping the old table drops
// its indexes, and migrateEventIndexes makes them again. It runs in Open's transaction.
func migrateEventKinds(ctx context.Context, tx *sql.Tx) error {
	var ddl string
	if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name='events'`).Scan(&ddl); err != nil {
		return err
	}
	if strings.Contains(ddl, "'"+EventBadgeAwarded+"'") {
		return nil
	}
	var seq sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name='events'`).Scan(&seq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, q := range []string{
		strings.Replace(eventsTable, "CREATE TABLE events", "CREATE TABLE events_new", 1),
		`INSERT INTO events_new(id,ts,kind,box,ref) SELECT id,ts,kind,box,ref FROM events ORDER BY id`,
		`DROP TABLE events`,
		`ALTER TABLE events_new RENAME TO events`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if seq.Valid {
		res, err := tx.ExecContext(ctx, `UPDATE sqlite_sequence SET seq=MAX(seq,?) WHERE name='events'`, seq.Int64)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 { // the old table was empty, so the new one has no counter yet
			if _, err := tx.ExecContext(ctx, `INSERT INTO sqlite_sequence(name,seq) VALUES('events',?)`, seq.Int64); err != nil {
				return err
			}
		}
	}
	return nil
}

// migrateEventIndexes makes each of eventsIndexes the journal lacks: all of them after
// migrateEvents or migrateEventKinds has made the table, and events_box_kind_ts on a journal made
// before that index was added.
func migrateEventIndexes(ctx context.Context, tx *sql.Tx) error {
	for _, q := range eventsIndexes {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// backfillEvents writes the journal for rows from before it existed, oldest first, with the online
// and offline rule live rows follow. Timestamps there are whole seconds.
func backfillEvents(ctx context.Context, tx *sql.Tx) error {
	type event struct {
		ms             int64
		kind, box, ref string
	}
	var evs []event
	type edge struct {
		at    int64
		delta int
	}
	edges := map[string][]edge{}
	err := scanRows(ctx, tx, func(rows *sql.Rows) error {
		var box string
		var on int64
		var off sql.NullInt64
		if err := rows.Scan(&box, &on, &off); err != nil {
			return err
		}
		edges[box] = append(edges[box], edge{on, +1})
		if off.Valid {
			edges[box] = append(edges[box], edge{off.Int64, -1})
		}
		return nil
	}, `SELECT box, connected_at, disconnected_at FROM connections`)
	if err != nil {
		return err
	}
	for box, es := range edges {
		// At the same second a connection opening comes first: a replacement keeps the box online.
		sort.Slice(es, func(i, j int) bool { return es[i].at < es[j].at || es[i].at == es[j].at && es[i].delta > es[j].delta })
		open := 0
		for _, e := range es {
			was := open
			open += e.delta
			switch {
			case was == 0 && open == 1:
				evs = append(evs, event{e.at * 1000, EventBoxOnline, box, ""})
			case was == 1 && open == 0:
				evs = append(evs, event{e.at * 1000, EventBoxOffline, box, ""})
			}
		}
	}
	for _, q := range []struct{ sql, kind string }{
		{`SELECT ts*1000+duration_ms, box, id FROM usage`, EventCall},
		{`SELECT created_at*1000, '', '' FROM keys WHERE owner_box=''`, EventKeyIssued},
	} {
		err := scanRows(ctx, tx, func(rows *sql.Rows) error {
			e := event{kind: q.kind}
			if err := rows.Scan(&e.ms, &e.box, &e.ref); err != nil {
				return err
			}
			evs = append(evs, e)
			return nil
		}, q.sql)
		if err != nil {
			return err
		}
	}
	rank := map[string]int{EventBoxOnline: 0, EventKeyIssued: 1, EventCall: 2, EventBoxOffline: 3}
	sort.Slice(evs, func(i, j int) bool {
		a, b := evs[i], evs[j]
		if a.ms != b.ms {
			return a.ms < b.ms
		}
		if a.kind != b.kind {
			return rank[a.kind] < rank[b.kind]
		}
		return a.box+a.ref < b.box+b.ref
	})
	for _, e := range evs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO events(ts,kind,box,ref) VALUES(?,?,?,?)`, e.ms, e.kind, e.box, e.ref); err != nil {
			return err
		}
	}
	return nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, at time.Time, kind, box, ref string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO events(ts,kind,box,ref) VALUES(?,?,?,?)`, at.UnixMilli(), kind, box, ref)
	return err
}

// Event is one journal row as the public sees it. Location is the box's declared location now ("",
// when none or the box was released). A call carries its usage row's figures; token counts and
// TTFTMS are nil when the engine did not report them. A badge award carries the badge's id in
// Badge, "" for every other kind.
type Event struct {
	ID                                     int64
	TS                                     time.Time
	Kind, Box, Location, Model, Badge      string
	PromptTokens, CompletionTokens, TTFTMS *int
	DurationMS, Status                     int
}

// Activity reads the journal without test boxes, disabled boxes, test rows, key_issued events, or
// box_online, box_offline and badge_awarded events from before boxSince, oldest first. With newest
// it returns the newest limit events; otherwise at most limit events after the id after. It also
// returns the highest id in the journal when it read, hidden events included, so a reader can move
// its cursor past events it is not shown.
func (s *Store) Activity(ctx context.Context, after int64, limit int, newest bool, boxSince time.Time) ([]Event, int64, error) {
	var max int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&max); err != nil {
		return nil, 0, err
	}
	query := sqlActivity + `ASC LIMIT ?`
	if newest {
		after, query = 0, sqlActivity+`DESC LIMIT ?`
	}
	rows, err := s.db.QueryContext(ctx, query, after, max, boxSince.UnixMilli(), limit)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var ms int64
		var p, c, f sql.NullInt64
		if err := rows.Scan(&e.ID, &ms, &e.Kind, &e.Box, &e.Location, &e.Model, &p, &c, &f, &e.DurationMS, &e.Status, &e.Badge); err != nil {
			return nil, 0, err
		}
		e.TS = time.UnixMilli(ms).UTC()
		e.PromptTokens, e.CompletionTokens, e.TTFTMS = intPtr(p), intPtr(c), intPtr(f)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if newest {
		slices.Reverse(out)
	}
	return out, max, nil
}

const sqlActivity = `SELECT e.id, e.ts, e.kind, e.box, COALESCE(b.location,''), COALESCE(u.model,''),
u.prompt_tokens, u.completion_tokens, u.ttft_ms, COALESCE(u.duration_ms,0), COALESCE(u.status,0),
CASE WHEN e.kind='badge_awarded' THEN e.ref ELSE '' END
FROM events e LEFT JOIN boxes b ON b.name=e.box LEFT JOIN usage u ON e.kind='call' AND u.id=e.ref
WHERE e.id>? AND e.id<=? AND substr(e.box,1,5)<>'test-' AND COALESCE(b.disabled,0)=0 AND COALESCE(u.test,0)=0
AND e.kind<>'key_issued' AND (e.kind NOT IN ('box_online','box_offline','badge_awarded') OR e.ts>=?)
ORDER BY e.id `

// CountEvents counts the journal's events of kind at or after since.
func (s *Store) CountEvents(ctx context.Context, kind string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, sqlCountEvents, kind, since.UnixMilli()).Scan(&n)
	return n, err
}

const sqlCountEvents = `SELECT COUNT(*) FROM events WHERE kind=? AND ts>=?`

const sqlServedSince = `SELECT e.box, e.ts, u.completion_tokens FROM events e JOIN usage u ON u.id=e.ref
WHERE e.kind=? AND e.ts>=? AND u.status BETWEEN 200 AND 299 AND u.test=0 ORDER BY e.id`

// Served is one served call (status 2xx): its box, when it finished, and the completion tokens the
// engine reported (nil without a report).
type Served struct {
	Box              string
	Finished         time.Time
	CompletionTokens *int
}

// ServedSince returns the served calls, test rows left out, that finished at or after since, by
// the journal's call time; the events_kind_ts index finds them.
func (s *Store) ServedSince(ctx context.Context, since time.Time) ([]Served, error) {
	rows, err := s.db.QueryContext(ctx, sqlServedSince, EventCall, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Served
	for rows.Next() {
		var sv Served
		var ms int64
		var c sql.NullInt64
		if err := rows.Scan(&sv.Box, &ms, &c); err != nil {
			return nil, err
		}
		sv.Finished, sv.CompletionTokens = time.UnixMilli(ms).UTC(), intPtr(c)
		out = append(out, sv)
	}
	return out, rows.Err()
}

// Who awards a badge: the gateway's rules or an admin over SSH.
const (
	SourceRule  = "rule"
	SourceAdmin = "admin"
)

// Award is one badge_awards row: a badge a box holds, the time its rule was first met (or an admin
// granted it), who awarded it, the admin's note, and the time it was revoked, nil while it stands.
// The table keeps both times in Unix milliseconds.
type Award struct {
	Box, Badge   string
	AwardedAt    time.Time
	Source, Note string
	RevokedAt    *time.Time
}

// Award records a's badge for its box unless the box has a row for that badge already, live or
// revoked, and reports whether it did. An admin award restores a revoked admin badge instead, at
// a.AwardedAt with a.Note. A new or restored award writes its badge_awarded event at a.AwardedAt in
// the same transaction.
func (s *Store) Award(ctx context.Context, a Award) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	at := a.AwardedAt.UnixMilli()
	n, err := rowsAffected(tx.ExecContext(ctx, `INSERT INTO badge_awards(box,badge,awarded_at,source,note) VALUES(?,?,?,?,?)
ON CONFLICT(box,badge) DO NOTHING`, a.Box, a.Badge, at, a.Source, a.Note))
	if err != nil {
		return false, err
	}
	if n == 0 && a.Source == SourceAdmin {
		n, err = rowsAffected(tx.ExecContext(ctx, `UPDATE badge_awards SET awarded_at=?, note=?, revoked_at=NULL
WHERE box=? AND badge=? AND source=? AND revoked_at IS NOT NULL`, at, a.Note, a.Box, a.Badge, SourceAdmin))
		if err != nil {
			return false, err
		}
	}
	if n == 0 {
		return false, nil
	}
	if err := insertEvent(ctx, tx, a.AwardedAt, EventBadgeAwarded, a.Box, a.Badge); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func rowsAffected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Revoke marks box's live award of badge revoked at at and deletes its badge_awarded events. The
// row stays, so the rules never award that badge to the box again; an admin award restores an
// admin badge. sql.ErrNoRows when the box holds no live award of the badge.
func (s *Store) Revoke(ctx context.Context, box, badge string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	err = changed(tx.ExecContext(ctx, `UPDATE badge_awards SET revoked_at=? WHERE box=? AND badge=? AND revoked_at IS NULL`,
		at.UnixMilli(), box, badge))
	if errors.Is(err, ErrStale) {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE kind=? AND box=? AND ref=?`, EventBadgeAwarded, box, badge); err != nil {
		return err
	}
	return tx.Commit()
}

const awardCols = `box,badge,awarded_at,source,note,revoked_at`

// awardRows returns the badge_awards rows that where selects, in award order: by the time each was
// awarded, then the order they were written.
func (s *Store) awardRows(ctx context.Context, where string, args ...any) ([]Award, error) {
	var out []Award
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var a Award
		var at int64
		var revoked sql.NullInt64
		if err := rows.Scan(&a.Box, &a.Badge, &at, &a.Source, &a.Note, &revoked); err != nil {
			return err
		}
		a.AwardedAt = time.UnixMilli(at).UTC()
		if revoked.Valid {
			t := time.UnixMilli(revoked.Int64).UTC()
			a.RevokedAt = &t
		}
		out = append(out, a)
		return nil
	}, `SELECT `+awardCols+` FROM badge_awards WHERE `+where+` ORDER BY awarded_at, rowid`, args...)
	return out, err
}

// Awards returns the badges box holds, in award order; revoked ones are left out.
func (s *Store) Awards(ctx context.Context, box string) ([]Award, error) {
	return s.awardRows(ctx, `box=? AND revoked_at IS NULL`, box)
}

// AwardRows returns every award row of box, revoked ones included, in award order.
func (s *Store) AwardRows(ctx context.Context, box string) ([]Award, error) {
	return s.awardRows(ctx, `box=?`, box)
}

// AwardsAll returns the badges every box holds, by box, each box's in award order; revoked ones are
// left out.
func (s *Store) AwardsAll(ctx context.Context) (map[string][]Award, error) {
	as, err := s.awardRows(ctx, `revoked_at IS NULL`)
	if err != nil {
		return nil, err
	}
	out := map[string][]Award{}
	for _, a := range as {
		out[a.Box] = append(out[a.Box], a)
	}
	return out, nil
}

// sqlOthersKey holds for a row u of box b made with a key other than the box's own: its owner key and
// the ones that key replaced.
const sqlOthersKey = `u.key_id<>b.owner_key_id AND NOT EXISTS (SELECT 1 FROM keys ok WHERE ok.id=u.key_id AND ok.owner_box=b.name)`

// The calls that count toward a box's rule badges: served (2xx), not test rows, made with a key
// other than the box's own owner key, and made since the box was created, so a released name's
// calls count for nothing on the box that takes the name next. Each goes by the journal's time for
// it, when it finished, in Unix milliseconds. The ledger keeps a call's start in whole seconds; the
// journal has the start plus the duration to the millisecond, and for calls from before it began
// the whole-second start plus the duration, as far as the records show. events_box_kind_ts finds
// the box's calls in that order.
const (
	// sqlCountedRow says a usage row u counts for its box b.
	sqlCountedRow = `u.status BETWEEN 200 AND 299 AND u.test=0
AND ` + sqlOthersKey + `
AND u.ts>=b.created_at`
	// sqlCountedEveryBox is every box's counted calls.
	sqlCountedEveryBox = `FROM events e JOIN usage u ON u.id=e.ref JOIN boxes b ON b.name=e.box
WHERE e.kind='call' AND ` + sqlCountedRow
	// sqlCountedPage and sqlPageEnd walk one box's calls in the order they finished. INDEXED BY holds
	// the walk to the box's own index, where the planner can choose every box's calls by time.
	sqlCountedPage = `SELECT e.id, e.ts, u.media_kind FROM events e INDEXED BY events_box_kind_ts CROSS JOIN usage u ON u.id=e.ref CROSS JOIN boxes b ON b.name=e.box
WHERE e.box=? AND e.kind='call' AND ` + sqlCountedRow + `
AND e.ts BETWEEN ? AND ? AND (e.ts,e.id)>(?,?) AND (e.ts,e.id)<=(?,?) AND e.id<=? ORDER BY e.ts, e.id`
	sqlPageEnd = `SELECT ts, id FROM events WHERE box=? AND kind='call' AND ts>=? AND (ts,id)>(?,?) ORDER BY ts, id LIMIT 1 OFFSET ?`
	// sqlCountedSince reads the journal by id. NOT INDEXED keeps the planner from the box's own index,
	// which would walk the box's whole history.
	sqlCountedSince = `SELECT e.id, e.ts, u.media_kind FROM events e NOT INDEXED CROSS JOIN usage u ON u.id=e.ref CROSS JOIN boxes b ON b.name=e.box
WHERE e.id>? AND e.id<=? AND e.box=? AND e.kind='call' AND ` + sqlCountedRow + ` ORDER BY e.id`
)

// CountedCall is a call that counts toward its box's rule badges: when it finished, and its media
// kind, "" for a chat.
type CountedCall struct {
	ID        int64
	Finished  time.Time
	MediaKind string
}

// JournalPos is a place in a box's calls, in the order they finished. Its zero value is before the
// first.
type JournalPos struct{ TS, ID int64 }

func scanCounted(out *[]CountedCall) func(*sql.Rows) error {
	return func(rows *sql.Rows) error {
		var c CountedCall
		var ms int64
		if err := rows.Scan(&c.ID, &ms, &c.MediaKind); err != nil {
			return err
		}
		c.Finished = time.UnixMilli(ms).UTC()
		*out = append(*out, c)
		return nil
	}
}

// LastEventID is the journal's highest id, 0 when it is empty.
func (s *Store) LastEventID(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&id)
	return id, err
}

// CountedPage walks up to limit of box's calls after pos, in the order they finished, and returns
// those that count and have an id up to upTo, where the page ended, and whether there may be more.
func (s *Store) CountedPage(ctx context.Context, box string, pos JournalPos, upTo int64, limit int) (calls []CountedCall, end JournalPos, more bool, err error) {
	end, more = JournalPos{math.MaxInt64, math.MaxInt64}, true
	err = s.db.QueryRowContext(ctx, sqlPageEnd, box, pos.TS, pos.TS, pos.ID, limit-1).Scan(&end.TS, &end.ID)
	if errors.Is(err, sql.ErrNoRows) {
		more, err = false, nil // the calls left are fewer than a page
	}
	if err != nil {
		return nil, pos, false, err
	}
	err = scanRows(ctx, s.db, scanCounted(&calls), sqlCountedPage, box, pos.TS, end.TS, pos.TS, pos.ID, end.TS, end.ID, upTo)
	return calls, end, more, err
}

// CountedSince returns box's counted calls that the journal took after the id after, up to upTo.
func (s *Store) CountedSince(ctx context.Context, box string, after, upTo int64) ([]CountedCall, error) {
	var out []CountedCall
	err := scanRows(ctx, s.db, scanCounted(&out), sqlCountedSince, after, upTo, box)
	return out, err
}

// Friend is a box that joined through another's invite link.
type Friend struct {
	Name      string
	CreatedAt time.Time
}

// Friends returns the boxes referrer brought in: enabled, no test box, and created at or after
// referrer was, by name. A box never counts as its own friend.
func (s *Store) Friends(ctx context.Context, referrer string) ([]Friend, error) {
	var out []Friend
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var f Friend
		var created int64
		if err := rows.Scan(&f.Name, &created); err != nil {
			return err
		}
		f.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, f)
		return nil
	}, `SELECT b.name, b.created_at FROM boxes r JOIN boxes b ON b.referred_by=r.name AND b.name<>r.name AND b.disabled=0
AND substr(b.name,1,5)<>'test-' AND b.created_at>=r.created_at WHERE r.name=? ORDER BY b.name`, referrer)
	return out, err
}

// OnlineSeconds sums box's connection durations, an open connection counted up to now, and returns
// the moment the sum reached threshold, nil while it has not. Connections that overlap (an agent
// that reconnected before the gateway closed its old one) each count, as in the card's hours
// online, so while they overlap the sum grows faster.
func (s *Store) OnlineSeconds(ctx context.Context, box string, threshold time.Duration, now time.Time) (float64, *time.Time, error) {
	cs, err := s.ListConnections(ctx, box)
	if err != nil {
		return 0, nil, err
	}
	type edge struct {
		at    time.Time
		delta int
	}
	var edges []edge
	for _, c := range cs {
		off := now
		if c.DisconnectedAt != nil {
			off = *c.DisconnectedAt
		}
		if off.Before(c.ConnectedAt) {
			continue
		}
		edges = append(edges, edge{c.ConnectedAt, +1}, edge{off, -1})
	}
	sort.SliceStable(edges, func(i, j int) bool { return edges[i].at.Before(edges[j].at) })
	var total time.Duration
	var reached *time.Time
	open := 0
	for i, e := range edges {
		if i > 0 && open > 0 {
			span := e.at.Sub(edges[i-1].at) * time.Duration(open)
			if reached == nil && total+span >= threshold {
				left := max(threshold-total, 0)
				t := edges[i-1].at.Add((left + time.Duration(open) - 1) / time.Duration(open)) // rounded up
				reached = &t
			}
			total += span
		}
		open += e.delta
	}
	return total.Seconds(), reached, nil
}

// Span is a period of time from From up to To.
type Span struct{ From, To time.Time }

// OnlineSpans returns the periods box was connected up to now, oldest first: connections that overlap
// or touch are one period, and an open connection ends at now.
func (s *Store) OnlineSpans(ctx context.Context, box string, now time.Time) ([]Span, error) {
	cs, err := s.ListConnections(ctx, box)
	if err != nil {
		return nil, err
	}
	var out []Span
	for _, c := range cs { // in the order they opened
		off := now
		if c.DisconnectedAt != nil && c.DisconnectedAt.Before(now) {
			off = *c.DisconnectedAt
		}
		if !off.After(c.ConnectedAt) {
			continue
		}
		if n := len(out); n > 0 && !c.ConnectedAt.After(out[n-1].To) {
			if off.After(out[n-1].To) {
				out[n-1].To = off
			}
			continue
		}
		out = append(out, Span{c.ConnectedAt, off})
	}
	return out, nil
}

// RecordBrowserTab records an authenticated vouched browser tab session so aggregate tab counts
// persist across disconnects and gateway restarts.
func (s *Store) RecordBrowserTab(ctx context.Context, id, keyID, displayName, model string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO browser_tabs(id,key_id,display_name,model,connected_at) VALUES(?,?,?,?,?)`,
		id, keyID, displayName, model, at.Unix())
	return err
}

// CountBrowserTabs returns the all-time count of vouched browser tabs added to the network.
func (s *Store) CountBrowserTabs(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM browser_tabs`).Scan(&n)
	return n, err
}

// migrateVouchSubjects rebuilds a vouches table whose CHECK predates the node subject. SQLite
// changes a CHECK only by making the table again, so the rows move to a new table and the index
// is made again. It runs in Open's transaction.
func migrateVouchSubjects(ctx context.Context, tx *sql.Tx) error {
	var ddl string
	if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name='vouches'`).Scan(&ddl); err != nil {
		return err
	}
	if strings.Contains(ddl, "'"+VouchSubjectNode+"'") {
		return nil
	}
	for _, q := range []string{
		`CREATE TABLE vouches_new (
  subject_type TEXT NOT NULL CHECK (subject_type IN ('box','key','node')),
  subject_id TEXT NOT NULL,
  voucher TEXT NOT NULL,
  vouched_at INTEGER NOT NULL,
  revoked_at INTEGER,
  PRIMARY KEY (subject_type, subject_id, voucher))`,
		`INSERT INTO vouches_new(subject_type,subject_id,voucher,vouched_at,revoked_at)
		 SELECT subject_type,subject_id,voucher,vouched_at,revoked_at FROM vouches`,
		`DROP TABLE vouches`,
		`ALTER TABLE vouches_new RENAME TO vouches`,
		`CREATE INDEX IF NOT EXISTS vouches_voucher ON vouches(voucher)`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
