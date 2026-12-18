// Package jobs queues and runs jellyseen jobs.
//
// A job is one compact pass, dry or real. Jobs wait in the jobs table and run
// one at a time, in the order they were queued. The work that changes Sonarr
// and Radarr (a job, or the follow-up check every 15 minutes) holds a lock in
// the database, so the two never overlap. A schedule queues a real job every
// interval; the interval is a dashboard setting, and 0 turns it off. The
// result of each job goes to a Notifier.
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/notify"
	"github.com/indiependente/jellyseen/internal/store"
)

// Job states.
const (
	StateQueued  = "queued"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// What queued a job.
const (
	Manual    = "manual"
	Scheduled = "schedule"
)

const (
	lockName        = "arr"
	intervalKey     = "interval_minutes"
	defaultInterval = 6 * time.Hour
	checkEvery      = 15 * time.Minute
	pollEvery       = 5 * time.Second
	scheduleEvery   = time.Minute
)

// Errors returned by the worker.
var (
	ErrLocked        = errors.New("another job or check is running")
	ErrNotApplicable = errors.New("only a finished scan can be applied")
	ErrApplied       = errors.New("this scan was already applied")
)

// Pass is the work a job does.
type Pass interface {
	Run(ctx context.Context, dry bool, only []string) (compact.Result, error)
	Check(ctx context.Context) error
}

// Notifier gets the result of each finished job.
type Notifier interface {
	JobFinished(ctx context.Context, j notify.Job) error
}

// Worker queues jobs and runs them one at a time.
type Worker struct {
	q       *store.Queries
	pass    Pass
	notes   Notifier
	log     *slog.Logger
	now     func() time.Time
	holder  string
	started time.Time
	wake    chan struct{}
}

// New returns a Worker.
func New(q *store.Queries, pass Pass, notes Notifier, log *slog.Logger) *Worker {
	host, _ := os.Hostname()

	return &Worker{
		q:       q,
		pass:    pass,
		notes:   notes,
		log:     log,
		now:     time.Now,
		holder:  fmt.Sprintf("%s/%d", host, os.Getpid()),
		started: time.Now(),
		wake:    make(chan struct{}, 1),
	}
}

// Recover fails the jobs a previous process left running and clears its
// locks. jellyseen runs as a single instance, so every lock at startup is
// stale.
func (w *Worker) Recover(ctx context.Context) error {
	return errors.Join(w.q.FailRunningJobs(ctx, w.now().Unix()), w.q.ClearLocks(ctx))
}

// Enqueue adds a job to the queue and returns its id. A dry job is a scan. A
// real job with a source searches the files that scan found; without one it
// scans and searches in one go, as scheduled jobs do.
func (w *Worker) Enqueue(ctx context.Context, dry bool, trigger string, source int64) (int64, error) {
	var d int64
	if dry {
		d = 1
	}
	id, err := w.q.EnqueueJob(ctx, store.EnqueueJobParams{
		DryRun: d, Trigger: trigger, SourceJobID: source, CreatedAt: w.now().Unix(),
	})
	if err != nil {
		return 0, err
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}

	return id, nil
}

// Apply queues a job that searches the files a finished scan found. A scan
// can be applied once.
func (w *Worker) Apply(ctx context.Context, scan int64) (int64, error) {
	j, err := w.q.GetJob(ctx, scan)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotApplicable
	}
	if err != nil {
		return 0, err
	}
	if j.DryRun != 1 || j.State != StateDone {
		return 0, ErrNotApplicable
	}
	if id, err := w.AppliedBy(ctx, scan); err != nil || id != 0 {
		return 0, errors.Join(err, ErrApplied)
	}

	return w.Enqueue(ctx, false, Manual, scan)
}

// AppliedBy returns the job that applied a scan, or 0.
func (w *Worker) AppliedBy(ctx context.Context, scan int64) (int64, error) {
	id, err := w.q.ApplyJobFor(ctx, scan)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}

	return id, err
}

func (w *Worker) lock(ctx context.Context) (bool, error) {
	n, err := w.q.AcquireLock(ctx, store.AcquireLockParams{Name: lockName, Holder: w.holder, AcquiredAt: w.now().Unix()})

	return n == 1, err
}

func (w *Worker) unlock(ctx context.Context) {
	if err := w.q.ReleaseLock(context.WithoutCancel(ctx), store.ReleaseLockParams{Name: lockName, Holder: w.holder}); err != nil {
		w.log.Error("release lock", "err", err)
	}
}

// RunNext runs the oldest queued job. It reports false when the queue is
// empty or the lock is held.
func (w *Worker) RunNext(ctx context.Context) (bool, error) {
	ok, err := w.lock(ctx)
	if err != nil || !ok {
		return false, err
	}
	defer w.unlock(ctx)

	job, err := w.q.ClaimNextJob(ctx, w.now().Unix())
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	dry := job.DryRun == 1
	var only []string
	if job.SourceJobID != 0 {
		if only, err = w.q.ListJobItemIDs(ctx, job.SourceJobID); err != nil {
			return true, errors.Join(err, w.q.FinishJob(context.WithoutCancel(ctx), store.FinishJobParams{
				State: StateFailed, Error: err.Error(), FinishedAt: w.now().Unix(), ID: job.ID,
			}))
		}
		only = append([]string{}, only...) // not nil, even for an empty scan
	}
	w.log.Info("job started", "job", job.ID, "dry_run", dry, "trigger", job.Trigger, "source", job.SourceJobID)
	res, runErr := w.pass.Run(ctx, dry, only)

	ctx = context.WithoutCancel(ctx) // record the outcome even on shutdown
	var errs []error
	var searched int64
	files := make([]notify.File, 0, len(res.Found))
	for _, f := range res.Found {
		if f.Action == compact.ActionSearching {
			searched++
		}
		files = append(files, notify.File{Title: f.Title, Size: f.Size})
		errs = append(errs, w.q.AddJobItem(ctx, store.AddJobItemParams{
			JobID: job.ID, JellyfinID: f.JellyfinID, Kind: f.Kind, Title: f.Title, OldSize: f.Size, Action: f.Action,
		}))
	}

	state, msg := StateDone, ""
	if runErr != nil {
		state, msg = StateFailed, runErr.Error()
	}
	errs = append(errs, w.q.FinishJob(ctx, store.FinishJobParams{
		State: state, Error: msg, Found: int64(len(res.Found)), Searched: searched, FinishedAt: w.now().Unix(), ID: job.ID,
	}))
	w.log.Info("job finished", "job", job.ID, "state", state, "found", len(res.Found), "searched", searched, "err", msg)
	// A notification that fails does not change the result of the job.
	if err := w.notes.JobFinished(ctx, notify.Job{
		ID: job.ID, DryRun: dry, SourceID: job.SourceJobID, State: state, Error: msg, Files: files,
	}); err != nil {
		w.log.Error("notify", "job", job.ID, "err", err)
	}

	return true, errors.Join(errs...)
}

// Check runs the follow-up check under the lock. It returns ErrLocked when a
// job is running.
func (w *Worker) Check(ctx context.Context) error {
	ok, err := w.lock(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrLocked
	}
	defer w.unlock(ctx)

	return w.pass.Check(ctx)
}

// Interval returns the time between scheduled jobs; 0 means no schedule.
func (w *Worker) Interval(ctx context.Context) (time.Duration, error) {
	v, err := w.q.GetSetting(ctx, intervalKey)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultInterval, nil
	}
	if err != nil {
		return 0, err
	}
	m, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("setting %s: %w", intervalKey, err)
	}

	return time.Duration(m) * time.Minute, nil
}

// SetInterval changes the time between scheduled jobs; 0 turns the schedule
// off.
func (w *Worker) SetInterval(ctx context.Context, d time.Duration) error {
	if d < 0 {
		return errors.New("the interval cannot be negative")
	}

	return w.q.SetSetting(ctx, store.SetSettingParams{Key: intervalKey, Value: strconv.FormatInt(int64(d/time.Minute), 10)})
}

// EnqueueIfDue queues a real scheduled job when one interval has passed since
// the last scheduled job, or since start for the first one. It does nothing
// while a scheduled job is queued or running.
func (w *Worker) EnqueueIfDue(ctx context.Context) (bool, error) {
	every, err := w.Interval(ctx)
	if err != nil || every == 0 {
		return false, err
	}
	pending, err := w.q.CountPendingScheduledJobs(ctx)
	if err != nil || pending > 0 {
		return false, err
	}
	last, err := w.q.LastScheduledJobAt(ctx)
	if err != nil {
		return false, err
	}
	base := w.started
	if t := time.Unix(last, 0); t.After(base) {
		base = t
	}
	if w.now().Sub(base) < every {
		return false, nil
	}
	_, err = w.Enqueue(ctx, false, Scheduled, 0)

	return err == nil, err
}

// Start runs the worker until ctx ends: it runs queued jobs, queues scheduled
// ones and runs the follow-up check.
func (w *Worker) Start(ctx context.Context) {
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()
	check := time.NewTicker(checkEvery)
	defer check.Stop()
	schedule := time.NewTicker(scheduleEvery)
	defer schedule.Stop()

	for {
		for {
			ran, err := w.RunNext(ctx)
			if err != nil {
				w.log.Error("run job", "err", err)
			}
			if !ran || ctx.Err() != nil {
				break
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-poll.C:
		case <-check.C:
			if err := w.Check(ctx); err != nil && !errors.Is(err, ErrLocked) {
				w.log.Error("check", "err", err)
			}
		case <-schedule.C:
			if _, err := w.EnqueueIfDue(ctx); err != nil {
				w.log.Error("schedule", "err", err)
			}
		}
	}
}
