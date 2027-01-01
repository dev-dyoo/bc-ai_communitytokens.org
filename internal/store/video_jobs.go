package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// VideoJobTime is how long the gateway knows a video job after it was made (ADR 0111). A box's engine
// keeps its files as long as it likes.
const VideoJobTime = 30 * 24 * time.Hour

const videoJobSchema = `
CREATE TABLE IF NOT EXISTS video_jobs (
  id TEXT NOT NULL, box TEXT NOT NULL, model TEXT NOT NULL, key_id TEXT NOT NULL, created_at INTEGER NOT NULL,
  fault_counted INTEGER NOT NULL DEFAULT 0, -- 1 once a download that the box failed has its ledger row
  PRIMARY KEY (id, box));
CREATE INDEX IF NOT EXISTS video_jobs_created_at ON video_jobs(created_at);
`

// VideoJob is one job that a box's engine took for a video call: the engine's id for it, the box, the
// model and the key that made it. The prompt and the file stay out.
type VideoJob struct {
	ID, Box, Model, KeyID string
	CreatedAt             time.Time
}

// AddVideoJob records j and deletes every job past VideoJobTime. An engine that gives an id again
// means a new job by it, which takes the place of the box's earlier one.
func (s *Store) AddVideoJob(ctx context.Context, j VideoJob) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM video_jobs WHERE created_at<=?`, j.CreatedAt.Add(-VideoJobTime).UnixNano()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO video_jobs(id,box,model,key_id,created_at) VALUES(?,?,?,?,?)
ON CONFLICT(id,box) DO UPDATE SET model=excluded.model, key_id=excluded.key_id, created_at=excluded.created_at, fault_counted=0`,
		j.ID, j.Box, j.Model, j.KeyID, j.CreatedAt.UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

// sqlEarlierHolder says that the job in video_jobs is older than its box, so an earlier holder of the
// box's name made it. A box's time is in whole seconds and a job's in nanoseconds.
const sqlEarlierHolder = `EXISTS (SELECT 1 FROM boxes b WHERE b.name=video_jobs.box AND b.created_at*1000000000>video_jobs.created_at)`

// VideoJobFor returns the job id that k may read at now: one that k made, or one on the box k owns, and
// none that is older than its box.
// box narrows it to that box's job; "" takes any box's, k's own first and then the newest, since two
// engines may give the same id. sql.ErrNoRows says that k has no such job, whoever else has.
func (s *Store) VideoJobFor(ctx context.Context, id, box string, k Key, now time.Time) (VideoJob, error) {
	j := VideoJob{ID: id}
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT box, model, key_id, created_at FROM video_jobs
WHERE id=? AND created_at>? AND (?='' OR box=?) AND (key_id=? OR box=?) AND NOT `+sqlEarlierHolder+`
ORDER BY key_id=? DESC, created_at DESC LIMIT 1`,
		id, now.Add(-VideoJobTime).UnixNano(), box, box, k.ID, k.OwnerBox, k.ID).Scan(&j.Box, &j.Model, &j.KeyID, &at)
	if err != nil {
		return VideoJob{}, err
	}
	j.CreatedAt = time.Unix(0, at).UTC()
	return j, nil
}

// forgetVideoJobs drops a released box's jobs: the name's next holder has other files.
func forgetVideoJobs(ctx context.Context, tx *sql.Tx, box string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM video_jobs WHERE box=?`, box)
	return err
}

// clearVideoJobs deletes the jobs of boxes that are gone and those of a name's earlier holder. A release
// from before the table leaves both behind when it gives a name back.
func clearVideoJobs(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM video_jobs WHERE box NOT IN (SELECT name FROM boxes) OR `+sqlEarlierHolder)
	return err
}

// CountVideoJobFault marks that a download of j failed through its box, and reports whether it is the
// first of the job's to be counted. A job replaced or forgotten since has none to count.
func (s *Store) CountVideoJobFault(ctx context.Context, j VideoJob) (first bool, err error) {
	err = changed(s.db.ExecContext(ctx, `UPDATE video_jobs SET fault_counted=1 WHERE id=? AND box=? AND created_at=? AND fault_counted=0`,
		j.ID, j.Box, j.CreatedAt.UnixNano()))
	if errors.Is(err, ErrStale) {
		return false, nil
	}
	return err == nil, err
}
