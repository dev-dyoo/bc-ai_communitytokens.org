package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrShowcaseOwner is returned when a publisher tries to overwrite a showcase slug owned by
// another box or key.
var ErrShowcaseOwner = errors.New("showcase belongs to another publisher")

// A showcase's OwnerID is one of these prefixes and a name: the box whose owner key published it, or
// the id of the ordinary key that did. ReleaseBox moves a box's showcases to the key that owned it,
// or to showcaseOwnerReleased when the box had none, which no caller matches.
const (
	ShowcaseOwnerBox      = "box:"
	ShowcaseOwnerKey      = "key:"
	showcaseOwnerReleased = "released:"
)

// Showcase is a user-published community portfolio persisted across gateway restarts.
type Showcase struct {
	ID         string
	OwnerID    string
	OwnerBox   string
	Publisher  string
	Title      string
	Summary    string
	CodeBox    string
	CodeModel  string
	ImageBox   string
	ImageModel string
	NodesJSON  string
	ItemCount  int
	UpdatedAt  time.Time
	HTML       string
}

// UpsertShowcase inserts or updates sc in SQLite, keeping every published showcase.
// If another owner_id already owns sc.ID, returns ErrShowcaseOwner without modifying the database.
func (s *Store) UpsertShowcase(ctx context.Context, sc Showcase) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var existingOwner string
	err = tx.QueryRowContext(ctx, `SELECT owner_id FROM showcases WHERE id=?`, sc.ID).Scan(&existingOwner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && existingOwner != sc.OwnerID {
		return ErrShowcaseOwner
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO showcases(id, owner_id, owner_box, publisher, title, summary, code_box, code_model, image_box, image_model, nodes_json, item_count, updated_at, html)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  owner_box=excluded.owner_box,
  publisher=excluded.publisher,
  title=excluded.title,
  summary=excluded.summary,
  code_box=excluded.code_box,
  code_model=excluded.code_model,
  image_box=excluded.image_box,
  image_model=excluded.image_model,
  nodes_json=excluded.nodes_json,
  item_count=excluded.item_count,
  updated_at=excluded.updated_at,
  html=excluded.html`,
		sc.ID, sc.OwnerID, sc.OwnerBox, sc.Publisher, sc.Title, sc.Summary,
		sc.CodeBox, sc.CodeModel, sc.ImageBox, sc.ImageModel, sc.NodesJSON, sc.ItemCount,
		sc.UpdatedAt.UnixNano(), sc.HTML)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ListShowcases returns persisted showcase metadata (newest first), omitting the HTML payload.
func (s *Store) ListShowcases(ctx context.Context) ([]Showcase, error) {
	out := []Showcase{}
	err := scanRows(ctx, s.db, func(rows *sql.Rows) error {
		var sc Showcase
		var ns int64
		if err := rows.Scan(&sc.ID, &sc.OwnerID, &sc.OwnerBox, &sc.Publisher, &sc.Title, &sc.Summary,
			&sc.CodeBox, &sc.CodeModel, &sc.ImageBox, &sc.ImageModel, &sc.NodesJSON, &sc.ItemCount, &ns); err != nil {
			return err
		}
		sc.UpdatedAt = time.Unix(0, ns).UTC()
		out = append(out, sc)
		return nil
	}, `SELECT id, owner_id, owner_box, publisher, title, summary, code_box, code_model, image_box, image_model, nodes_json, item_count, updated_at
FROM showcases ORDER BY updated_at DESC`)
	return out, err
}

// ShowcaseVersion says when the showcase id was published last, in nanoseconds, and how many bytes its page has, or
// ErrNoRows. octet_length reads the row's head alone.
func (s *Store) ShowcaseVersion(ctx context.Context, id string) (updatedAt, size int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT updated_at, octet_length(html) FROM showcases WHERE id=?`, id).Scan(&updatedAt, &size)
	return updatedAt, size, err
}

// GetShowcase returns one persisted showcase including its HTML payload, or ErrNoRows.
func (s *Store) GetShowcase(ctx context.Context, id string) (Showcase, error) {
	var sc Showcase
	var ns int64
	err := s.db.QueryRowContext(ctx, `
SELECT id, owner_id, owner_box, publisher, title, summary, code_box, code_model, image_box, image_model, nodes_json, item_count, updated_at, html
FROM showcases WHERE id=?`, id).Scan(
		&sc.ID, &sc.OwnerID, &sc.OwnerBox, &sc.Publisher, &sc.Title, &sc.Summary,
		&sc.CodeBox, &sc.CodeModel, &sc.ImageBox, &sc.ImageModel, &sc.NodesJSON, &sc.ItemCount, &ns, &sc.HTML)
	if err != nil {
		return Showcase{}, err
	}
	sc.UpdatedAt = time.Unix(0, ns).UTC()
	return sc, nil
}
