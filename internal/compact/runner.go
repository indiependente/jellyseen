// Package compact replaces watched, large files with compact releases.
//
// A run has three steps:
//  1. check the searches in progress: a new file means done, a finished
//     search with nothing queued (or the timeout) means no release;
//  2. give each Sonarr series that jellyseen moved to the compact profile its
//     original profile back, once none of its episodes is still searching;
//  3. find watched files over the size limits and start a compact search.
//
// Radarr has a profile per movie, so a movie moves to the compact profile for
// good. Sonarr has a profile per series only, so the series moves to the
// compact profile until the search for the watched episodes finishes. A
// replaced episode is unmonitored, or Sonarr would upgrade it back to the
// original profile.
package compact

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/store"
)

// Item states.
const (
	StateCandidate = "candidate" // dry run: would be replaced
	StateSearching = "searching"
	StateDone      = "done"
	StateNoRelease = "no_release"
)

// ErrBusy is returned when a run is already in progress.
var ErrBusy = errors.New("a run is already in progress")

// Watched lists the items the user has watched.
type Watched interface {
	PlayedItems(ctx context.Context) ([]jellyfin.Item, error)
}

type commands interface {
	CommandDone(ctx context.Context, id int) (bool, error)
	Queue(ctx context.Context) (arr.Queue, error)
}

// TV is the part of Sonarr that the runner uses.
type TV interface {
	commands
	Series(ctx context.Context) ([]arr.Series, error)
	Episodes(ctx context.Context, seriesID int) ([]arr.EpisodeInfo, error)
	Episode(ctx context.Context, id int) (arr.EpisodeInfo, error)
	EpisodeFileSize(ctx context.Context, fileID int) (int64, error)
	SetSeriesProfile(ctx context.Context, seriesID, profileID int) error
	SearchEpisodes(ctx context.Context, episodeIDs []int) (int, error)
	UnmonitorEpisodes(ctx context.Context, episodeIDs []int) error
}

// Movies is the part of Radarr that the runner uses.
type Movies interface {
	commands
	MovieByTmdb(ctx context.Context, tmdbID int) (*arr.MovieInfo, error)
	Movie(ctx context.Context, id int) (*arr.MovieInfo, error)
	SetMovieProfile(ctx context.Context, movieID, profileID int) error
	SearchMovie(ctx context.Context, movieID int) (int, error)
}

// Settings control what counts as large and how long to wait for a release.
type Settings struct {
	TVProfileID     int
	MovieProfileID  int
	EpisodeMinBytes int64
	MovieMinBytes   int64
	DryRun          bool
	Timeout         time.Duration // give up on a search after this long
	Grace           time.Duration // wait this long after a search before trusting an empty queue
	RetryAfter      time.Duration // search again for an item that had no release
}

// Report describes the last run.
type Report struct {
	At       time.Time
	Duration time.Duration
	Err      error
}

// Runner replaces watched, large files. It is safe for concurrent use: only
// one run happens at a time.
type Runner struct {
	watched Watched
	tv      TV
	movies  Movies
	q       *store.Queries
	s       Settings
	log     *slog.Logger
	now     func() time.Time

	mu   sync.Mutex
	last Report
}

// New returns a Runner.
func New(w Watched, tv TV, movies Movies, q *store.Queries, s Settings, log *slog.Logger) *Runner {
	return &Runner{watched: w, tv: tv, movies: movies, q: q, s: s, log: log, now: time.Now}
}

// DryRun reports whether the runner only records candidates.
func (r *Runner) DryRun() bool { return r.s.DryRun }

// Last returns the report of the last finished run.
func (r *Runner) Last() Report {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.last
}

// Run does one pass. It returns ErrBusy when another pass is running.
func (r *Runner) Run(ctx context.Context) error {
	if !r.mu.TryLock() {
		return ErrBusy
	}
	defer r.mu.Unlock()

	start := r.now()
	err := errors.Join(r.reconcile(ctx), r.restoreFlips(ctx), r.discover(ctx))
	r.last = Report{At: start, Duration: r.now().Sub(start), Err: err}
	if err != nil {
		r.log.Error("run finished with errors", "err", err)
	}

	return err
}

// Check follows the searches in progress and restores series profiles, without
// looking for new watched items. It returns ErrBusy when a run is in progress.
func (r *Runner) Check(ctx context.Context) error {
	if !r.mu.TryLock() {
		return ErrBusy
	}
	defer r.mu.Unlock()

	return errors.Join(r.reconcile(ctx), r.restoreFlips(ctx))
}

func (r *Runner) reconcile(ctx context.Context) error {
	items, err := r.q.ListItemsByState(ctx, StateSearching)
	if err != nil || len(items) == 0 {
		return err
	}

	var tvQueue, movieQueue *arr.Queue
	var errs []error
	for _, it := range items {
		var c commands = r.tv
		var newFile int
		var newSize int64
		var queued bool
		switch it.Kind {
		case string(jellyfin.Movie):
			c = r.movies
			m, err := r.movies.Movie(ctx, int(it.ArrID))
			if err != nil {
				errs = append(errs, err)

				continue
			}
			if m != nil {
				newFile, newSize = m.FileID, m.Size
			}
			if movieQueue == nil {
				q, err := r.movies.Queue(ctx)
				if err != nil {
					errs = append(errs, err)

					continue
				}
				movieQueue = &q
			}
			queued = movieQueue.Movies[int(it.ArrID)]
		default:
			ep, err := r.tv.Episode(ctx, int(it.ArrID))
			if err != nil {
				errs = append(errs, err)

				continue
			}
			if ep.HasFile {
				newFile = ep.FileID
			}
			if newFile != 0 && int64(newFile) != it.OldFileID {
				if newSize, err = r.tv.EpisodeFileSize(ctx, newFile); err != nil {
					errs = append(errs, err)

					continue
				}
			}
			if tvQueue == nil {
				q, err := r.tv.Queue(ctx)
				if err != nil {
					errs = append(errs, err)

					continue
				}
				tvQueue = &q
			}
			queued = tvQueue.Episodes[int(it.ArrID)]
		}

		if newFile != 0 && int64(newFile) != it.OldFileID {
			if it.Kind == string(jellyfin.Episode) {
				if err := r.tv.UnmonitorEpisodes(ctx, []int{int(it.ArrID)}); err != nil {
					errs = append(errs, err)

					continue
				}
			}
			r.log.Info("replaced", "title", it.Title, "old", it.OldSize, "new", newSize)
			errs = append(errs, r.finish(ctx, it, StateDone, "", newSize))

			continue
		}
		if queued {
			continue
		}

		age := r.now().Sub(time.Unix(it.UpdatedAt, 0))
		switch {
		case age > r.s.Timeout:
			errs = append(errs, r.finish(ctx, it, StateNoRelease, "no compact release after "+r.s.Timeout.String(), 0))
		case age > r.s.Grace:
			done, err := c.CommandDone(ctx, int(it.CommandID))
			if err != nil {
				errs = append(errs, err)

				continue
			}
			if done {
				errs = append(errs, r.finish(ctx, it, StateNoRelease, "the search found no compact release", 0))
			}
		}
	}

	return errors.Join(errs...)
}

func (r *Runner) finish(ctx context.Context, it store.Item, state, reason string, size int64) error {
	if state == StateNoRelease {
		r.log.Info("no compact release", "title", it.Title, "reason", reason)
	}

	return r.q.FinishItem(ctx, store.FinishItemParams{
		State: state, Reason: reason, NewSize: size, UpdatedAt: r.now().Unix(), JellyfinID: it.JellyfinID,
	})
}

func (r *Runner) restoreFlips(ctx context.Context) error {
	flips, err := r.q.ListFlips(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range flips {
		n, err := r.q.CountSearchingInSeries(ctx, f.SeriesID)
		if err != nil || n > 0 {
			errs = append(errs, err)

			continue
		}
		if err := r.tv.SetSeriesProfile(ctx, int(f.SeriesID), int(f.OriginalProfileID)); err != nil {
			errs = append(errs, err)

			continue
		}
		r.log.Info("restored series profile", "series", f.SeriesID, "profile", f.OriginalProfileID)
		errs = append(errs, r.q.DeleteFlip(ctx, f.SeriesID))
	}

	return errors.Join(errs...)
}

// due reports whether a watched item should be checked, and whether jellyfin
// already acted on it before.
func (r *Runner) due(ctx context.Context, id string) (due, known bool, err error) {
	it, err := r.q.GetItem(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	switch it.State {
	case StateSearching, StateDone:
		return false, true, nil
	case StateNoRelease:
		return r.now().Sub(time.Unix(it.UpdatedAt, 0)) > r.s.RetryAfter, true, nil
	}

	return true, it.State != StateCandidate, nil
}

func (r *Runner) discover(ctx context.Context) error {
	watched, err := r.watched.PlayedItems(ctx)
	if err != nil {
		return err
	}

	var errs []error
	bySeries := map[int][]jellyfin.Item{}
	var order []int
	for _, it := range watched {
		due, known, err := r.due(ctx, it.ID)
		if err != nil || !due {
			errs = append(errs, err)

			continue
		}
		switch it.Kind {
		case jellyfin.Movie:
			errs = append(errs, r.movie(ctx, it, known))
		case jellyfin.Episode:
			if _, ok := bySeries[it.SeriesTvdbID]; !ok {
				order = append(order, it.SeriesTvdbID)
			}
			bySeries[it.SeriesTvdbID] = append(bySeries[it.SeriesTvdbID], it)
		}
	}
	if len(order) == 0 {
		return errors.Join(errs...)
	}

	series, err := r.tv.Series(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	byTvdb := map[int]arr.Series{}
	for _, s := range series {
		byTvdb[s.TvdbID] = s
	}
	for _, tvdb := range order {
		s, ok := byTvdb[tvdb]
		if !ok {
			continue
		}
		errs = append(errs, r.episodes(ctx, s, bySeries[tvdb]))
	}

	return errors.Join(errs...)
}

func (r *Runner) movie(ctx context.Context, it jellyfin.Item, known bool) error {
	m, err := r.movies.MovieByTmdb(ctx, it.TmdbID)
	if err != nil || m == nil || m.FileID == 0 || m.Size < r.s.MovieMinBytes {
		return err
	}
	// A movie the user put on the compact profile is as small as it gets.
	if m.QualityProfileID == r.s.MovieProfileID && !known {
		return nil
	}

	item := store.UpsertItemParams{
		JellyfinID: it.ID, Kind: string(it.Kind), Title: it.Title,
		ArrID: int64(m.ID), OldFileID: int64(m.FileID), OldSize: m.Size,
	}
	if r.s.DryRun {
		return r.save(ctx, item, StateCandidate, "would switch to the compact profile and search")
	}
	if err := r.movies.SetMovieProfile(ctx, m.ID, r.s.MovieProfileID); err != nil {
		return err
	}
	cmd, err := r.movies.SearchMovie(ctx, m.ID)
	if err != nil {
		return err
	}
	item.CommandID = int64(cmd)
	r.log.Info("searching compact release", "title", it.Title, "size", m.Size)

	return r.save(ctx, item, StateSearching, "")
}

func (r *Runner) episodes(ctx context.Context, s arr.Series, watched []jellyfin.Item) error {
	_, err := r.q.GetFlip(ctx, int64(s.ID))
	flipped := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// A series the user put on the compact profile is as small as it gets.
	if s.QualityProfileID == r.s.TVProfileID && !flipped {
		return nil
	}

	eps, err := r.tv.Episodes(ctx, s.ID)
	if err != nil {
		return err
	}
	type key struct{ season, number int }
	byNumber := map[key]arr.EpisodeInfo{}
	for _, e := range eps {
		byNumber[key{e.Season, e.Number}] = e
	}

	var targets []store.UpsertItemParams
	for _, it := range watched {
		e, ok := byNumber[key{it.Season, it.Episode}]
		if !ok || !e.HasFile {
			continue
		}
		size, err := r.tv.EpisodeFileSize(ctx, e.FileID)
		if err != nil {
			return err
		}
		if size < r.s.EpisodeMinBytes {
			continue
		}
		targets = append(targets, store.UpsertItemParams{
			JellyfinID: it.ID, Kind: string(it.Kind), Title: it.Title, ArrID: int64(e.ID),
			SeriesID: int64(s.ID), OldFileID: int64(e.FileID), OldSize: size,
		})
	}
	if len(targets) == 0 {
		return nil
	}

	if r.s.DryRun {
		var errs []error
		for _, t := range targets {
			errs = append(errs, r.save(ctx, t, StateCandidate, "would search this episode on the compact profile"))
		}

		return errors.Join(errs...)
	}

	if !flipped {
		// Record the original profile first, so a crash cannot lose it.
		if err := r.q.InsertFlip(ctx, store.InsertFlipParams{
			SeriesID: int64(s.ID), OriginalProfileID: int64(s.QualityProfileID), FlippedAt: r.now().Unix(),
		}); err != nil {
			return err
		}
		if err := r.tv.SetSeriesProfile(ctx, s.ID, r.s.TVProfileID); err != nil {
			return fmt.Errorf("switch series %d to compact: %w", s.ID, err)
		}
	}
	ids := make([]int, len(targets))
	for i, t := range targets {
		ids[i] = int(t.ArrID)
	}
	cmd, err := r.tv.SearchEpisodes(ctx, ids)
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range targets {
		t.CommandID = int64(cmd)
		r.log.Info("searching compact release", "title", t.Title, "size", t.OldSize)
		errs = append(errs, r.save(ctx, t, StateSearching, ""))
	}

	return errors.Join(errs...)
}

func (r *Runner) save(ctx context.Context, p store.UpsertItemParams, state, reason string) error {
	now := r.now().Unix()
	p.State, p.Reason, p.CreatedAt, p.UpdatedAt = state, reason, now, now

	return r.q.UpsertItem(ctx, p)
}
