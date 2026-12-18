package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/notify"
	"github.com/indiependente/jellyseen/internal/store"
)

type fakePass struct {
	runs   []bool // dry flag of each run
	only   [][]string
	checks int
	found  []compact.Found
	err    error
}

func (f *fakePass) Run(_ context.Context, dry bool, only []string) (compact.Result, error) {
	f.runs = append(f.runs, dry)
	f.only = append(f.only, only)

	return compact.Result{Found: f.found}, f.err
}

func (f *fakePass) Check(context.Context) error {
	f.checks++

	return nil
}

// fakeNotifier records the results it gets, and can fail.
type fakeNotifier struct {
	jobs []notify.Job
	err  error
}

func (f *fakeNotifier) JobFinished(_ context.Context, j notify.Job) error {
	f.jobs = append(f.jobs, j)

	return f.err
}

type harness struct {
	notes *fakeNotifier
	w     *Worker
	q     *store.Queries
	pass  *fakePass
	clock time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	h := &harness{q: store.New(conn), pass: &fakePass{}, notes: &fakeNotifier{}, clock: time.Unix(1_800_000_000, 0)}
	h.w = New(h.q, h.pass, h.notes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.w.now = func() time.Time { return h.clock }
	h.w.started = h.clock

	return h
}

func (h *harness) job(t *testing.T, id int64) store.Job {
	t.Helper()
	j, err := h.q.GetJob(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}

	return j
}

func TestJobsRunInOrderWithTheirDryFlag(t *testing.T) {
	h := newHarness(t)
	h.pass.found = []compact.Found{{JellyfinID: "m1", Kind: "movie", Title: "Arrival", Size: 20e9, Action: compact.ActionCandidate}}
	ctx := t.Context()

	dry, _ := h.w.Enqueue(ctx, true, Manual, 0)
	real, _ := h.w.Enqueue(ctx, false, Manual, 0)

	for range 2 {
		if ran, err := h.w.RunNext(ctx); err != nil || !ran {
			t.Fatalf("ran = %v, %v", ran, err)
		}
	}
	if ran, err := h.w.RunNext(ctx); err != nil || ran {
		t.Fatalf("ran an empty queue: %v, %v", ran, err)
	}

	if !slices.Equal(h.pass.runs, []bool{true, false}) {
		t.Fatalf("runs = %v", h.pass.runs)
	}
	for _, id := range []int64{dry, real} {
		if j := h.job(t, id); j.State != StateDone || j.Found != 1 || j.FinishedAt == 0 {
			t.Fatalf("job %d = %+v", id, j)
		}
	}
	items, err := h.q.ListJobItems(ctx, dry)
	if err != nil || len(items) != 1 || items[0].Title != "Arrival" || items[0].Action != compact.ActionCandidate {
		t.Fatalf("items = %+v, %v", items, err)
	}
}

func TestSearchedCountsOnlySearches(t *testing.T) {
	h := newHarness(t)
	h.pass.found = []compact.Found{
		{JellyfinID: "a", Kind: "movie", Title: "A", Size: 1, Action: compact.ActionSearching},
		{JellyfinID: "b", Kind: "movie", Title: "B", Size: 1, Action: compact.ActionSearching},
	}
	id, _ := h.w.Enqueue(t.Context(), false, Manual, 0)
	if _, err := h.w.RunNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if j := h.job(t, id); j.Found != 2 || j.Searched != 2 {
		t.Fatalf("job = %+v", j)
	}
}

func TestFailedPassKeepsItsFindings(t *testing.T) {
	h := newHarness(t)
	h.pass.found = []compact.Found{{JellyfinID: "m1", Kind: "movie", Title: "Arrival", Size: 1, Action: compact.ActionSearching}}
	h.pass.err = errors.New("sonarr: 500")

	id, _ := h.w.Enqueue(t.Context(), false, Manual, 0)
	if _, err := h.w.RunNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if j := h.job(t, id); j.State != StateFailed || j.Error != "sonarr: 500" || j.Found != 1 {
		t.Fatalf("job = %+v", j)
	}
}

func TestLockBlocksJobsAndChecks(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if _, err := h.q.AcquireLock(ctx, store.AcquireLockParams{Name: lockName, Holder: "other", AcquiredAt: 1}); err != nil {
		t.Fatal(err)
	}

	id, _ := h.w.Enqueue(ctx, false, Manual, 0)
	if ran, err := h.w.RunNext(ctx); err != nil || ran {
		t.Fatalf("ran while locked: %v, %v", ran, err)
	}
	if j := h.job(t, id); j.State != StateQueued {
		t.Fatalf("job = %+v", j)
	}
	if err := h.w.Check(ctx); !errors.Is(err, ErrLocked) {
		t.Fatalf("check err = %v", err)
	}

	// The lock is released after each job and check.
	if err := h.q.ReleaseLock(ctx, store.ReleaseLockParams{Name: lockName, Holder: "other"}); err != nil {
		t.Fatal(err)
	}
	if ran, _ := h.w.RunNext(ctx); !ran {
		t.Fatal("job did not run after the lock was released")
	}
	if err := h.w.Check(ctx); err != nil || h.pass.checks != 1 {
		t.Fatalf("check = %v, checks %d", err, h.pass.checks)
	}
	if err := h.w.Check(ctx); err != nil {
		t.Fatalf("lock not released by the check: %v", err)
	}
}

func TestRecover(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	id, _ := h.w.Enqueue(ctx, false, Manual, 0)
	if _, err := h.q.ClaimNextJob(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.q.AcquireLock(ctx, store.AcquireLockParams{Name: lockName, Holder: "dead", AcquiredAt: 1}); err != nil {
		t.Fatal(err)
	}

	if err := h.w.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if j := h.job(t, id); j.State != StateFailed {
		t.Fatalf("job = %+v", j)
	}
	if err := h.w.Check(ctx); err != nil {
		t.Fatalf("lock not cleared: %v", err)
	}
}

func TestSchedule(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()

	if d, err := h.w.Interval(ctx); err != nil || d != 6*time.Hour {
		t.Fatalf("default interval = %v, %v", d, err)
	}

	// The first scheduled job comes one interval after start.
	h.clock = h.clock.Add(5 * time.Hour)
	if due, _ := h.w.EnqueueIfDue(ctx); due {
		t.Fatal("scheduled before the interval")
	}
	h.clock = h.clock.Add(time.Hour)
	if due, err := h.w.EnqueueIfDue(ctx); err != nil || !due {
		t.Fatalf("not scheduled after the interval: %v", err)
	}
	if due, _ := h.w.EnqueueIfDue(ctx); due {
		t.Fatal("scheduled twice while one is pending")
	}

	jobs, _ := h.q.ListJobs(ctx, 10)
	if len(jobs) != 1 || jobs[0].Trigger != Scheduled || jobs[0].DryRun != 0 {
		t.Fatalf("jobs = %+v", jobs)
	}

	// After it runs, the next one is one interval after it was queued.
	if _, err := h.w.RunNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.w.SetInterval(ctx, 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(time.Hour)
	if due, _ := h.w.EnqueueIfDue(ctx); due {
		t.Fatal("scheduled before the new interval")
	}
	h.clock = h.clock.Add(time.Hour)
	if due, _ := h.w.EnqueueIfDue(ctx); !due {
		t.Fatal("not scheduled after the new interval")
	}

	// Zero turns the schedule off.
	if _, err := h.w.RunNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.w.SetInterval(ctx, 0); err != nil {
		t.Fatal(err)
	}
	h.clock = h.clock.Add(100 * time.Hour)
	if due, _ := h.w.EnqueueIfDue(ctx); due {
		t.Fatal("scheduled with the schedule off")
	}
}

func TestApplySearchesOnlyTheScannedFiles(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.pass.found = []compact.Found{
		{JellyfinID: "m1", Kind: "movie", Title: "Arrival", Size: 20e9, Action: compact.ActionCandidate},
		{JellyfinID: "e1", Kind: "episode", Title: "Pilot", Size: 5e9, Action: compact.ActionCandidate},
	}
	scan, _ := h.w.Enqueue(ctx, true, Manual, 0)
	if _, err := h.w.RunNext(ctx); err != nil {
		t.Fatal(err)
	}

	apply, err := h.w.Apply(ctx, scan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.w.Apply(ctx, scan); !errors.Is(err, ErrApplied) {
		t.Fatalf("second apply err = %v", err)
	}
	if _, err := h.w.RunNext(ctx); err != nil {
		t.Fatal(err)
	}

	only := h.pass.only[1]
	slices.Sort(only)
	if h.pass.runs[1] || !slices.Equal(only, []string{"e1", "m1"}) {
		t.Fatalf("apply ran dry=%v only=%v", h.pass.runs[1], only)
	}
	if j := h.job(t, apply); j.SourceJobID != scan || j.DryRun != 0 {
		t.Fatalf("apply job = %+v", j)
	}
	if got, err := h.w.AppliedBy(ctx, scan); err != nil || got != apply {
		t.Fatalf("applied by = %d, %v", got, err)
	}
}

func TestApplyNeedsAFinishedScan(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	real, _ := h.w.Enqueue(ctx, false, Manual, 0)
	queuedScan, _ := h.w.Enqueue(ctx, true, Manual, 0)

	for _, id := range []int64{real, queuedScan, 999} {
		if _, err := h.w.Apply(ctx, id); !errors.Is(err, ErrNotApplicable) {
			t.Errorf("job %d: err = %v", id, err)
		}
	}
}

func TestEachFinishedJobIsNotified(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.pass.found = []compact.Found{{JellyfinID: "m1", Kind: "movie", Title: "Arrival", Size: 20e9, Action: compact.ActionCandidate}}

	scan, _ := h.w.Enqueue(ctx, true, Manual, 0)
	if _, err := h.w.RunNext(ctx); err != nil {
		t.Fatal(err)
	}
	apply, err := h.w.Apply(ctx, scan)
	if err != nil {
		t.Fatal(err)
	}
	h.pass.err = errors.New("sonarr: 500")
	// A notification that fails must not fail the job.
	h.notes.err = errors.New("telegram: chat not found")
	if _, err := h.w.RunNext(ctx); err != nil {
		t.Fatal(err)
	}

	want := []notify.Job{
		{ID: scan, DryRun: true, State: StateDone, Files: []notify.File{{Title: "Arrival", Size: 20e9}}},
		{ID: apply, SourceID: scan, State: StateFailed, Error: "sonarr: 500", Files: []notify.File{{Title: "Arrival", Size: 20e9}}},
	}
	if !reflect.DeepEqual(h.notes.jobs, want) {
		t.Fatalf("notified %+v\nwant %+v", h.notes.jobs, want)
	}
	if j := h.job(t, apply); j.State != StateFailed || j.Error != "sonarr: 500" {
		t.Fatalf("job = %+v", j)
	}
}
