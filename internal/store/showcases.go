package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrShowcaseOwner is returned when a publisher tries to overwrite a showcase slug owned by
// another box or key. The other two say that a page would bring the pages past a total (ShowcaseRoom).
var (
	ErrShowcaseOwner         = errors.New("showcase belongs to another publisher")
	ErrShowcasePublisherFull = errors.New("the publisher's showcase pages hold all they may")
	ErrShowcaseGatewayFull   = errors.New("the gateway's showcase pages hold all they may")
)

// ShowcaseRoom is how many bytes the pages of one publisher and those of the whole gateway may hold; 0
// is no total.
type ShowcaseRoom struct{ Publisher, Gateway int64 }

// ShowcasePageLeast is what a page counts for at the least, so that the totals bound the number of pages
// too, and with it the list of them.
const ShowcasePageLeast = 256 << 10

// ShowcaseUse is what the pages hold now, as the totals count it.
type ShowcaseUse struct {
	Pages                   int
	Bytes, LargestPublisher int64
}

// sqlPageSize is what a page counts for. octet_length reads the row's head alone. A GROUP BY or an ORDER BY
// in the same SELECT would take the page itself into its sort, so ShowcaseUse groups in a later step.
const sqlPageSize = `MAX(octet_length(html), 262144)`

// ShowcaseUse adds up the pages. The sizes go into a table of their own before they are grouped, so the
// sort holds an owner and a number for each page.
func (s *Store) ShowcaseUse(ctx context.Context) (ShowcaseUse, error) {
	var u ShowcaseUse
	err := s.db.QueryRowContext(ctx, `WITH pages AS MATERIALIZED (SELECT owner_id, `+sqlPageSize+` AS size FROM showcases)
SELECT COALESCE(SUM(n),0), COALESCE(SUM(size),0), COALESCE(MAX(size),0)
FROM (SELECT COUNT(*) AS n, SUM(size) AS size FROM pages GROUP BY owner_id)`).Scan(&u.Pages, &u.Bytes, &u.LargestPublisher)
	return u, err
}

// roomForShowcase reports whether sc fits into room. The page it takes the place of counts for nothing,
// and a page that is no larger than that one always fits.
func roomForShowcase(ctx context.Context, tx *sql.Tx, sc Showcase, room ShowcaseRoom) error {
	var old, publisher, gateway int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size) FILTER (WHERE id=?),0), COALESCE(SUM(size) FILTER (WHERE owner_id=?),0), COALESCE(SUM(size),0)
FROM (SELECT id, owner_id, `+sqlPageSize+` AS size FROM showcases)`, sc.ID, sc.OwnerID).Scan(&old, &publisher, &gateway); err != nil {
		return err
	}
	more := max(int64(len(sc.HTML)), ShowcasePageLeast) - old
	switch {
	case more <= 0:
	case room.Publisher > 0 && publisher+more > room.Publisher:
		return ErrShowcasePublisherFull
	case room.Gateway > 0 && gateway+more > room.Gateway:
		return ErrShowcaseGatewayFull
	}
	return nil
}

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

// UpsertShowcase is PublishShowcase with no totals.
func (s *Store) UpsertShowcase(ctx context.Context, sc Showcase) error {
	return s.PublishShowcase(ctx, sc, ShowcaseRoom{})
}

// PublishShowcase inserts or updates sc in SQLite, keeping every published showcase.
// If another owner_id already owns sc.ID, returns ErrShowcaseOwner without modifying the database, and
// likewise ErrShowcasePublisherFull or ErrShowcaseGatewayFull when sc does not fit into room. The totals
// are added up in the transaction that writes the page, so two publishers cannot both take the last room.
func (s *Store) PublishShowcase(ctx context.Context, sc Showcase, room ShowcaseRoom) error {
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
	if err := roomForShowcase(ctx, tx, sc, room); err != nil {
		return err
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

// RemoveShowcase deletes the page id and returns its publisher and its size, or ErrNoRows.
func (s *Store) RemoveShowcase(ctx context.Context, id string) (publisher string, size int64, err error) {
	err = s.db.QueryRowContext(ctx, `DELETE FROM showcases WHERE id=? RETURNING publisher, octet_length(html)`, id).Scan(&publisher, &size)
	return publisher, size, err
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
