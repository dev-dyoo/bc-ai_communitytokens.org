package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	// ErrGatewayTaken is returned when enrolling a constellation gateway whose id already exists.
	ErrGatewayTaken = errors.New("gateway id is already enrolled")
	// ErrGatewayInviteUsed is returned when a constellation gateway invite code was already redeemed.
	ErrGatewayInviteUsed = errors.New("gateway invite was already used")
	// ErrGatewayAddress is returned when a gateway names another address than the one approved for it.
	ErrGatewayAddress = errors.New("gateway address is not the approved one")
	// ErrGatewayID is returned when a gateway enrolls under another id than the one its invite is for.
	ErrGatewayID = errors.New("gateway id is not the approved one")
	// ErrGatewayHeld is returned when a gateway enrolls under a held id with an invite tied to no id.
	ErrGatewayHeld = errors.New("gateway id is held")
)

// GatewayInvite is a one-time steward invite allowing an external community gateway to join the
// hub's Constellation directory. Code holds the SHA-256 hex digest of the invite secret. ApprovedID
// and PublicURL are the one id and the one normalized origin it enrolls; "" takes what it is used
// with. GatewayID is the gateway that used it.
type GatewayInvite struct {
	Code       string
	Note       string
	CreatedAt  time.Time
	UsedAt     *time.Time
	GatewayID  string
	ApprovedID string
	PublicURL  string
}

// ConstellationGateway is a community gateway enrolled at this hub via invite.
type ConstellationGateway struct {
	ID              string
	Name            string
	PublicURL       string
	Location        string
	PublicKey       string // base64url-encoded Ed25519 public key
	TokenHash       string // SHA-256 hex digest of the ctg_... bearer token
	OptInDashboard  bool
	OpenToMembers   bool
	Disabled        bool
	EnrolledAt      time.Time
	LastHeartbeatAt *time.Time
	HeartbeatJSON   string
	HeartbeatSig    string
}

const constellationCols = `id, name, public_url, location, public_key, token_hash, opt_in_dashboard, open_to_members, disabled, enrolled_at, last_heartbeat_at, heartbeat_json, heartbeat_sig`

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func scanConstellationGateway(row interface{ Scan(...any) error }) (ConstellationGateway, error) {
	var g ConstellationGateway
	var optIn, openMem, disabled int
	var enrolledAt int64
	var lastHB sql.NullInt64
	if err := row.Scan(
		&g.ID, &g.Name, &g.PublicURL, &g.Location, &g.PublicKey, &g.TokenHash,
		&optIn, &openMem, &disabled, &enrolledAt, &lastHB, &g.HeartbeatJSON, &g.HeartbeatSig,
	); err != nil {
		return ConstellationGateway{}, err
	}
	g.OptInDashboard = optIn != 0
	g.OpenToMembers = openMem != 0
	g.Disabled = disabled != 0
	g.EnrolledAt = time.Unix(enrolledAt, 0).UTC()
	if lastHB.Valid {
		t := time.Unix(lastHB.Int64, 0).UTC()
		g.LastHeartbeatAt = &t
	}
	return g, nil
}

// AddGatewayInvite records a new one-time constellation gateway invite: its Code, Note, ApprovedID,
// PublicURL and CreatedAt.
func (s *Store) AddGatewayInvite(ctx context.Context, inv GatewayInvite) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO gateway_invites(code, note, approved_id, public_url, created_at) VALUES(?,?,?,?,?)`,
		inv.Code, inv.Note, inv.ApprovedID, inv.PublicURL, inv.CreatedAt.UTC().Unix())
	return err
}

// WithdrawGatewayInvite deletes the unused invite whose Code is codeHash. It returns ErrNoRows when
// there is none, a used one included.
func (s *Store) WithdrawGatewayInvite(ctx context.Context, codeHash string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM gateway_invites WHERE code=? AND used_at IS NULL`, codeHash)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRows
	}
	return nil
}

// ListGatewayInvites lists all issued gateway invites newest first.
func (s *Store) ListGatewayInvites(ctx context.Context) ([]GatewayInvite, error) {
	var out []GatewayInvite
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var inv GatewayInvite
		var created int64
		var used sql.NullInt64
		if err := rows.Scan(&inv.Code, &inv.Note, &created, &used, &inv.GatewayID, &inv.ApprovedID, &inv.PublicURL); err != nil {
			return err
		}
		inv.CreatedAt = time.Unix(created, 0).UTC()
		if used.Valid {
			t := time.Unix(used.Int64, 0).UTC()
			inv.UsedAt = &t
		}
		out = append(out, inv)
		return nil
	}, `SELECT code, note, created_at, used_at, gateway_id, approved_id, public_url FROM gateway_invites ORDER BY created_at DESC, code`)
	return out, err
}

// EnrollConstellationGateway atomically consumes an unused gateway invite and registers gw.
// Returns ErrNoRows for an unknown invite, ErrGatewayInviteUsed when already consumed, ErrGatewayID
// when the invite is for another id than gw.ID, ErrGatewayHeld when held says gw.ID needs an invite
// tied to it and this one is tied to none, ErrGatewayAddress when the invite is for another address
// than gw.PublicURL, and ErrGatewayTaken when gw.ID is already registered. A refused enrollment
// leaves the invite as it was.
func (s *Store) EnrollConstellationGateway(ctx context.Context, inviteHash string, gw ConstellationGateway, held bool, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var usedAt sql.NullInt64
	var approvedID, approvedURL string
	err = tx.QueryRowContext(ctx, `SELECT used_at, approved_id, public_url FROM gateway_invites WHERE code=?`, inviteHash).
		Scan(&usedAt, &approvedID, &approvedURL)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoRows
	}
	if err != nil {
		return err
	}
	if usedAt.Valid {
		return ErrGatewayInviteUsed
	}
	switch {
	case approvedID != "" && approvedID != gw.ID:
		return ErrGatewayID
	case approvedID == "" && held:
		return ErrGatewayHeld
	case approvedURL != "" && approvedURL != gw.PublicURL:
		return ErrGatewayAddress
	}

	var existing string
	err = tx.QueryRowContext(ctx, `SELECT id FROM constellation_gateways WHERE id=?`, gw.ID).Scan(&existing)
	if err == nil {
		return ErrGatewayTaken
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	ts := now.UTC().Unix()
	if _, err := tx.ExecContext(ctx,
		`UPDATE gateway_invites SET used_at=?, gateway_id=? WHERE code=? AND used_at IS NULL`,
		ts, gw.ID, inviteHash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO constellation_gateways(id, name, public_url, location, public_key, token_hash, opt_in_dashboard, open_to_members, disabled, enrolled_at)
		 VALUES(?,?,?,?,?,?,?,?,0,?)`,
		gw.ID, gw.Name, gw.PublicURL, gw.Location, gw.PublicKey, gw.TokenHash,
		boolToInt(gw.OptInDashboard), boolToInt(gw.OpenToMembers), ts); err != nil {
		return err
	}
	return tx.Commit()
}

// GetConstellationGateway returns one enrolled gateway by id, or ErrNoRows.
func (s *Store) GetConstellationGateway(ctx context.Context, id string) (ConstellationGateway, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+constellationCols+` FROM constellation_gateways WHERE id=?`, id)
	return scanConstellationGateway(row)
}

// ConstellationGatewayByTokenHash looks up an enrolled gateway by its bearer token SHA-256 hash.
func (s *Store) ConstellationGatewayByTokenHash(ctx context.Context, tokenHash string) (ConstellationGateway, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+constellationCols+` FROM constellation_gateways WHERE token_hash=?`, tokenHash)
	return scanConstellationGateway(row)
}

// ListConstellationGateways lists all enrolled community gateways ordered by id.
func (s *Store) ListConstellationGateways(ctx context.Context) ([]ConstellationGateway, error) {
	var out []ConstellationGateway
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		g, err := scanConstellationGateway(rows)
		if err != nil {
			return err
		}
		out = append(out, g)
		return nil
	}, `SELECT `+constellationCols+` FROM constellation_gateways ORDER BY id`)
	return out, err
}

// UpdateConstellationHeartbeat stores the latest verified signed heartbeat and declared metadata of
// the gateway id, which stands at publicURL. A heartbeat never writes the address, which
// SetConstellationURL alone changes: when the gateway stands at another one, the update changes
// nothing and returns ErrGatewayAddress. It returns ErrNoRows when there is no such gateway.
func (s *Store) UpdateConstellationHeartbeat(ctx context.Context, id, name, publicURL, location string, optIn, openToMembers bool, hbJSON, hbSig string, at time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE constellation_gateways
		 SET name=?, location=?, opt_in_dashboard=?, open_to_members=?, last_heartbeat_at=?, heartbeat_json=?, heartbeat_sig=?
		 WHERE id=? AND public_url=?`,
		name, location, boolToInt(optIn), boolToInt(openToMembers), at.UTC().Unix(), hbJSON, hbSig, id, publicURL)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if _, err := s.GetConstellationGateway(ctx, id); err != nil {
		return err
	}
	return ErrGatewayAddress
}

// SetConstellationURL moves an enrolled gateway to another origin, on the hub steward's word.
func (s *Store) SetConstellationURL(ctx context.Context, id, publicURL string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE constellation_gateways SET public_url=? WHERE id=?`, publicURL, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRows
	}
	return nil
}

// SetConstellationOptIn toggles whether an enrolled gateway opts into the Constellation dashboard.
func (s *Store) SetConstellationOptIn(ctx context.Context, id string, optIn bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE constellation_gateways SET opt_in_dashboard=? WHERE id=?`, boolToInt(optIn), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRows
	}
	return nil
}

// SetConstellationDisabled disables or re-enables an enrolled gateway on the hub.
func (s *Store) SetConstellationDisabled(ctx context.Context, id string, disabled bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE constellation_gateways SET disabled=? WHERE id=?`, boolToInt(disabled), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRows
	}
	return nil
}

// DeleteConstellationGateway permanently removes an enrolled gateway from the hub.
func (s *Store) DeleteConstellationGateway(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM constellation_gateways WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRows
	}
	return nil
}
