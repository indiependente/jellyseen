// Package compact replaces watched, large files with compact releases.
//
// A run has three steps:
//  1. check the searches in progress: a new file means done, a finished
//     search with nothing queued (or the timeout) means no release;
//  2. give each Sonarr series that jellyseen moved to the compact profile its
//     original profile back, once none of its episodes is still searching;
//  3. find watched files over the size limits and start a compact search. A
//     file counts as watched when each Jellyfin user of its title watched it.
//     A movie or a series with the skip tag is never searched.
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
	"slices"
	"time"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

// Item states.
const (
	StateSearching = "searching"
	StateDone      = "done"
	StateNoRelease = "no_release"
)

// What a run did with a file it found.
const (
	ActionCandidate = "candidate" // dry run: would search
	ActionSearching = "searching"
)

// Found is a watched file over the size limit that a run found.
type Found struct {
	JellyfinID string
	Kind       string
	Title      string
	Size       int64
	Action     string
}

// Result lists what a run found, in the order it found it.
type Result struct {
	Found []Found
}

// Watched lists the items a Jellyfin user has watched.
type Watched interface {
	PlayedItems(ctx context.Context, userID string) ([]jellyfin.Item, error)
}

type commands interface {
	// TagID returns the id of a tag, or 0 when the app does not have it.
	TagID(ctx context.Context, label string) (int, error)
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
	Users           []string // ids of the default Jellyfin users
	TVProfileID     int
	MovieProfileID  int
	EpisodeMinBytes int64
	MovieMinBytes   int64
	Timeout         time.Duration // give up on a search after this long
	Grace           time.Duration // wait this long after a search before trusting an empty queue
	RetryAfter      time.Duration // search again for an item that had no release
	SkipTag         string        // titles with this Radarr or Sonarr tag are never replaced
}

// Runner replaces watched, large files. It is not safe for concurrent use:
// the caller runs one pass or check at a time.
type Runner struct {
	watched Watched
	tv      TV
	movies  Movies
	q       *store.Queries
	s       Settings
	log     *slog.Logger
	now     func() time.Time
}

// New returns a Runner.
func New(w Watched, tv TV, movies Movies, q *store.Queries, s Settings, log *slog.Logger) *Runner {
	return &Runner{watched: w, tv: tv, movies: movies, q: q, s: s, log: log, now: time.Now}
}

// Run does one pass. In a dry run it only reads from Jellyfin, Sonarr and
// Radarr, and reports the files it would search. When only is not nil, the
// pass looks at those Jellyfin items alone; each is checked again, so an item
// that is no longer watched or large is skipped.
func (r *Runner) Run(ctx context.Context, dry bool, only []string) (Result, error) {
	p := &pass{Runner: r, dry: dry}
	if only != nil {
		p.only = map[string]bool{}
		for _, id := range only {
			p.only[id] = true
		}
	}
	err := errors.Join(r.reconcile(ctx), r.restoreFlips(ctx), p.discover(ctx))

	return Result{Found: p.found}, err
}

// Check follows the searches in progress and restores series profiles, without
// looking for new watched items.
func (r *Runner) Check(ctx context.Context) error {
	return errors.Join(r.reconcile(ctx), r.restoreFlips(ctx))
}

// pass holds the state of one Run.
type pass struct {
	*Runner
	dry   bool
	only  map[string]bool // nil: every watched item
	found []Found
	// Ids of the skip tag in Radarr and in Sonarr. 0: no title is skipped.
	movieSkipTag, tvSkipTag int
}

// skipTags reads the id of the skip tag from each app. The label is the same
// in the two apps, but the ids are not.
func (r *pass) skipTags(ctx context.Context) (err error) {
	if r.s.SkipTag == "" {
		return nil
	}
	if r.movieSkipTag, err = r.movies.TagID(ctx, r.s.SkipTag); err != nil {
		return fmt.Errorf("radarr tags: %w", err)
	}
	if r.tvSkipTag, err = r.tv.TagID(ctx, r.s.SkipTag); err != nil {
		return fmt.Errorf("sonarr tags: %w", err)
	}

	return nil
}

// tagged reports whether a title has the skip tag.
func tagged(tags []int, skip int) bool { return skip != 0 && slices.Contains(tags, skip) }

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

// due reports whether a watched item should be checked, and whether jellyseen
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

	return true, true, nil
}

// watchedByAll returns the items that each user of their title has watched.
// The users of a title are its own selection, or else the default users.
func (r *Runner) watchedByAll(ctx context.Context) ([]jellyfin.Item, error) {
	own, err := settings.TitleUsers(ctx, r.q)
	if err != nil {
		return nil, err
	}
	users := slices.Clone(r.s.Users)
	for _, ids := range own {
		users = append(users, ids...)
	}
	slices.Sort(users)
	users = slices.Compact(users)

	played := map[string]map[string]bool{} // user id, then item id
	seen := map[string]bool{}
	var all []jellyfin.Item
	for _, u := range users {
		items, err := r.watched.PlayedItems(ctx, u)
		if err != nil {
			return nil, fmt.Errorf("played items of user %s: %w", u, err)
		}
		played[u] = map[string]bool{}
		for _, it := range items {
			played[u][it.ID] = true
			if !seen[it.ID] {
				seen[it.ID] = true
				all = append(all, it)
			}
		}
	}

	return slices.DeleteFunc(all, func(it jellyfin.Item) bool {
		title := settings.Title{Kind: settings.KindMovie, ProviderID: it.TmdbID}
		if it.Kind == jellyfin.Episode {
			title = settings.Title{Kind: settings.KindSeries, ProviderID: it.SeriesTvdbID}
		}
		need, ok := own[title]
		if !ok {
			need = r.s.Users
		}

		return len(need) == 0 || slices.ContainsFunc(need, func(u string) bool { return !played[u][it.ID] })
	}), nil
}

func (r *pass) discover(ctx context.Context) error {
	watched, err := r.watchedByAll(ctx)
	if err != nil {
		return err
	}
	if err := r.skipTags(ctx); err != nil {
		return err
	}

	var errs []error
	bySeries := map[int][]jellyfin.Item{}
	var order []int
	for _, it := range watched {
		if r.only != nil && !r.only[it.ID] {
			continue
		}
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

func (r *pass) movie(ctx context.Context, it jellyfin.Item, known bool) error {
	m, err := r.movies.MovieByTmdb(ctx, it.TmdbID)
	if err != nil || m == nil || m.FileID == 0 || m.Size < r.s.MovieMinBytes || tagged(m.Tags, r.movieSkipTag) {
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
	if r.dry {
		return r.record(ctx, item)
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

	return r.record(ctx, item)
}

func (r *pass) episodes(ctx context.Context, s arr.Series, watched []jellyfin.Item) error {
	if tagged(s.Tags, r.tvSkipTag) {
		return nil
	}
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

	if r.dry {
		var errs []error
		for _, t := range targets {
			errs = append(errs, r.record(ctx, t))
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
		errs = append(errs, r.record(ctx, t))
	}

	return errors.Join(errs...)
}

// record adds a file to the result and, in a real run, stores the search.
func (r *pass) record(ctx context.Context, p store.UpsertItemParams) error {
	action := ActionSearching
	if r.dry {
		action = ActionCandidate
	}
	r.found = append(r.found, Found{JellyfinID: p.JellyfinID, Kind: p.Kind, Title: p.Title, Size: p.OldSize, Action: action})
	if r.dry {
		return nil
	}
	now := r.now().Unix()
	p.State, p.CreatedAt, p.UpdatedAt = StateSearching, now, now

	return r.q.UpsertItem(ctx, p)
}
