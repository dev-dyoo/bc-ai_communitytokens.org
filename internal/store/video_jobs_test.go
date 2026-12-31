package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestVideoJobs(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	add := func(id, box, key string, at time.Time) {
		t.Helper()
		must(t, s.AddVideoJob(t.Context(), VideoJob{ID: id, Box: box, Model: "wan-" + key, KeyID: key, CreatedAt: at}))
	}
	// check reads job id on box as k, and wants the job made by key on wantBox, or none for "".
	check := func(what, id, box string, k Key, now time.Time, wantBox, key string) {
		t.Helper()
		j, err := s.VideoJobFor(t.Context(), id, box, k, now)
		if wantBox == "" {
			if !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("%s: %+v %v, want no such job", what, j, err)
			}
			return
		}
		if err != nil || j.ID != id || j.Box != wantBox || j.KeyID != key || j.Model != "wan-"+key {
			t.Errorf("%s: %+v %v, want %s's job on %s", what, j, err, key, wantBox)
		}
	}
	one, two, owner := Key{ID: "k1"}, Key{ID: "k2"}, Key{ID: "k3", OwnerBox: "box-a"}

	add("job_1", "box-a", "k1", at)
	check("the maker, on the box", "job_1", "box-a", one, at, "box-a", "k1")
	check("the maker, on any box", "job_1", "", one, at, "box-a", "k1")
	check("the maker, on another box", "job_1", "box-b", one, at, "", "")
	check("the box's owner", "job_1", "box-a", owner, at, "box-a", "k1")
	check("another key", "job_1", "box-a", two, at, "", "")
	check("another key, on any box", "job_1", "", two, at, "", "")
	check("another id", "job_2", "", one, at, "", "")

	// Two boxes give one id. Each key reads its own job, and the owner's own job goes first.
	add("job_1", "box-b", "k3", at.Add(-time.Hour))
	check("the owner's own job", "job_1", "", owner, at, "box-b", "k3")
	check("the first key's job still", "job_1", "", one, at, "box-a", "k1")
	add("job_1", "box-c", "k1", at.Add(time.Nanosecond))
	check("the newest of a key's two", "job_1", "", one, at, "box-c", "k1")

	// An engine that gives an id again has a new job by it.
	add("job_1", "box-a", "k2", at.Add(time.Second))
	check("the new job's maker", "job_1", "box-a", two, at, "box-a", "k2")
	check("the earlier maker", "job_1", "box-a", one, at, "", "")

	// A job is known for VideoJobTime, and the next one made deletes it.
	add("job_9", "box-d", "k1", at)
	check("right before its end", "job_9", "", one, at.Add(VideoJobTime-1), "box-d", "k1")
	check("at its end", "job_9", "", one, at.Add(VideoJobTime), "", "")
	add("job_10", "box-d", "k1", at.Add(VideoJobTime))
	var n int
	must(t, s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM video_jobs WHERE id='job_9'`).Scan(&n))
	if n != 0 {
		t.Error("a job past its time stays in the table")
	}
}

// TestReleaseForgetsVideoJobs: the next holder of a box's name has none of its jobs.
func TestReleaseForgetsVideoJobs(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	at := time.Now()
	must(t, s.InsertBox(t.Context(), Box{Name: "box-a", OwnerKeyID: "k3", CreatedAt: at}))
	for _, box := range []string{"box-a", "box-b"} {
		must(t, s.AddVideoJob(t.Context(), VideoJob{ID: "job_1", Box: box, KeyID: "k1", CreatedAt: at}))
	}
	must(t, s.ReleaseBox(t.Context(), "box-a"))
	if _, err := s.VideoJobFor(t.Context(), "job_1", "box-a", Key{ID: "k1"}, at); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("the released box's job: %v, want none", err)
	}
	if _, err := s.VideoJobFor(t.Context(), "job_1", "box-b", Key{ID: "k1"}, at); err != nil {
		t.Errorf("the other box's job: %v", err)
	}
}

// TestVideoJobOfAnEarlierHolder: a job older than its box belongs to the name's earlier holder. Its key
// does not find it, and the next open clears it, as it clears the job of a box that is gone.
func TestVideoJobOfAnEarlierHolder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	must(t, err)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(t.Context(), Box{Name: "box-a", CreatedAt: at}))
	jobs := []VideoJob{
		{ID: "job_1", Box: "box-a", KeyID: "k1", CreatedAt: at.Add(-1)},
		{ID: "job_2", Box: "box-a", KeyID: "k1", CreatedAt: at},
		{ID: "job_3", Box: "box-gone", KeyID: "k1", CreatedAt: at},
	}
	for _, j := range jobs {
		must(t, s.AddVideoJob(t.Context(), j))
	}
	for _, box := range []string{"box-a", ""} {
		for _, k := range []Key{{ID: "k1"}, {ID: "k3", OwnerBox: "box-a"}} {
			if j, err := s.VideoJobFor(t.Context(), "job_1", box, k, at); !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("%s on %q, the earlier holder's job: %+v %v, want none", k.ID, box, j, err)
			}
			if _, err := s.VideoJobFor(t.Context(), "job_2", box, k, at); err != nil {
				t.Errorf("%s on %q, a job as old as the box: %v", k.ID, box, err)
			}
		}
	}
	must(t, s.Close())

	s, err = Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s.Close() }()
	var left []string
	must(t, scanRows(t.Context(), s.db, scanString(&left), `SELECT id FROM video_jobs ORDER BY id`))
	if !slices.Equal(left, []string{"job_2"}) {
		t.Errorf("jobs after the next open: %q, want job_2 alone", left)
	}
}

// TestCountVideoJobFault: a job's failed download counts once, through a restart too, and a new job by
// the same id counts afresh.
func TestCountVideoJobFault(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ct.db")
	s, err := Open(t.Context(), path)
	must(t, err)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	must(t, s.InsertBox(t.Context(), Box{Name: "box-a", CreatedAt: at}))
	job := VideoJob{ID: "job_1", Box: "box-a", KeyID: "k1", CreatedAt: at.Add(time.Nanosecond)}
	count := func(what string, j VideoJob, want bool) {
		t.Helper()
		if first, err := s.CountVideoJobFault(t.Context(), j); err != nil || first != want {
			t.Errorf("%s: %v %v, want %v", what, first, err, want)
		}
	}
	must(t, s.AddVideoJob(t.Context(), job))
	count("the first", job, true)
	count("the second", job, false)
	must(t, s.Close())
	s, err = Open(t.Context(), path)
	must(t, err)
	defer func() { _ = s.Close() }()
	count("after a restart", job, false)

	next := job
	next.CreatedAt = at.Add(time.Second)
	must(t, s.AddVideoJob(t.Context(), next))
	count("the replaced job", job, false)
	count("the new job by its id", next, true)
	count("a job on no list", VideoJob{ID: "job_9", Box: "box-a", CreatedAt: at}, false)
}

// TestVideoJobsBesideAnOlderGateway: a database without the table gets it at the next open. The older
// release, which a rollback brings back, uses the tables it knows, and the jobs are there after it.
func TestVideoJobsBesideAnOlderGateway(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ct.db")
	at := time.Now()
	open := func() *Store {
		t.Helper()
		s, err := Open(t.Context(), path)
		must(t, err)
		return s
	}
	s := open()
	_, err := s.db.ExecContext(t.Context(), `DROP TABLE video_jobs`) // the older release's database
	must(t, err)
	must(t, s.InsertBox(t.Context(), Box{Name: "box-a", CreatedAt: at}))
	must(t, s.Close())

	s = open()
	must(t, s.AddVideoJob(t.Context(), VideoJob{ID: "job_1", Box: "box-a", KeyID: "k1", CreatedAt: at}))
	must(t, s.InsertUsage(t.Context(), Usage{ID: "u1", TS: at, Box: "box-a", KeyID: "k1", Status: 200})) // as the older release writes
	must(t, s.Close())

	s = open()
	defer func() { _ = s.Close() }()
	if _, err := s.VideoJobFor(t.Context(), "job_1", "", Key{ID: "k1"}, at); err != nil {
		t.Errorf("the job after both releases: %v", err)
	}
	if _, err := s.GetBox(t.Context(), "box-a"); err != nil {
		t.Errorf("the box after both releases: %v", err)
	}
}
