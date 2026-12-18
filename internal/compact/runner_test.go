package compact

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

const (
	gb        = int64(1_000_000_000)
	tvCompact = 10
	mvCompact = 25
)

// fakeWatched holds the played items of each user id.
type fakeWatched map[string][]jellyfin.Item

func (f fakeWatched) PlayedItems(_ context.Context, userID string) ([]jellyfin.Item, error) {
	return f[userID], nil
}

type fakeArr struct {
	series      []arr.Series
	episodes    map[int][]arr.EpisodeInfo // by series
	fileSizes   map[int]int64
	movies      map[int]*arr.MovieInfo // by tmdb id
	queue       arr.Queue
	commandDone bool
	tags        map[string]int // tag id by label

	profileSets [][2]int
	searches    [][]int
	unmonitored []int
}

func newFakeArr() *fakeArr {
	return &fakeArr{
		episodes:  map[int][]arr.EpisodeInfo{},
		fileSizes: map[int]int64{},
		movies:    map[int]*arr.MovieInfo{},
		queue:     arr.Queue{Episodes: map[int]bool{}, Movies: map[int]bool{}},
	}
}

func (f *fakeArr) Series(context.Context) ([]arr.Series, error) { return f.series, nil }

func (f *fakeArr) TagID(_ context.Context, label string) (int, error) { return f.tags[label], nil }

func (f *fakeArr) Episodes(_ context.Context, id int) ([]arr.EpisodeInfo, error) {
	return f.episodes[id], nil
}

func (f *fakeArr) Episode(_ context.Context, id int) (arr.EpisodeInfo, error) {
	for _, eps := range f.episodes {
		for _, e := range eps {
			if e.ID == id {
				return e, nil
			}
		}
	}

	return arr.EpisodeInfo{}, nil
}

func (f *fakeArr) EpisodeFileSize(_ context.Context, id int) (int64, error) {
	return f.fileSizes[id], nil
}

func (f *fakeArr) SetSeriesProfile(_ context.Context, id, p int) error {
	f.profileSets = append(f.profileSets, [2]int{id, p})

	return nil
}

func (f *fakeArr) SearchEpisodes(_ context.Context, ids []int) (int, error) {
	f.searches = append(f.searches, ids)

	return 1, nil
}

func (f *fakeArr) UnmonitorEpisodes(_ context.Context, ids []int) error {
	f.unmonitored = append(f.unmonitored, ids...)

	return nil
}

func (f *fakeArr) CommandDone(context.Context, int) (bool, error) { return f.commandDone, nil }

func (f *fakeArr) Queue(context.Context) (arr.Queue, error) { return f.queue, nil }

func (f *fakeArr) MovieByTmdb(_ context.Context, tmdb int) (*arr.MovieInfo, error) {
	return f.movies[tmdb], nil
}

func (f *fakeArr) Movie(_ context.Context, id int) (*arr.MovieInfo, error) {
	for _, m := range f.movies {
		if m.ID == id {
			return m, nil
		}
	}

	return nil, nil
}

func (f *fakeArr) SetMovieProfile(_ context.Context, id, p int) error {
	f.profileSets = append(f.profileSets, [2]int{id, p})

	return nil
}

func (f *fakeArr) SearchMovie(_ context.Context, id int) (int, error) {
	f.searches = append(f.searches, []int{id})

	return 2, nil
}

type harness struct {
	r     *Runner
	users fakeWatched
	tv    *fakeArr
	mv    *fakeArr
	q     *store.Queries
	clock time.Time
	dry   bool
	last  Result
}

func newHarness(t *testing.T, watched []jellyfin.Item, dryRun bool) *harness {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	h := &harness{users: fakeWatched{"u1": watched}, tv: newFakeArr(), mv: newFakeArr(), q: store.New(conn), clock: time.Unix(1_800_000_000, 0)}
	h.r = New(h.users, h.tv, h.mv, h.q, Settings{
		Users:           []string{"u1"},
		TVProfileID:     tvCompact,
		MovieProfileID:  mvCompact,
		EpisodeMinBytes: 3 * gb,
		MovieMinBytes:   10 * gb,
		Timeout:         24 * time.Hour,
		Grace:           15 * time.Minute,
		RetryAfter:      7 * 24 * time.Hour,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.r.now = func() time.Time { return h.clock }
	h.dry = dryRun

	return h
}

func (h *harness) run(t *testing.T) {
	t.Helper()
	res, err := h.r.Run(t.Context(), h.dry, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.last = res
}

func (h *harness) state(t *testing.T, id string) store.Item {
	t.Helper()
	it, err := h.q.GetItem(t.Context(), id)
	if err != nil {
		t.Fatalf("item %s: %v", id, err)
	}

	return it
}

var (
	arrival = jellyfin.Item{ID: "m1", Kind: jellyfin.Movie, Title: "Arrival", TmdbID: 329865}
	pilot   = jellyfin.Item{ID: "e1", Kind: jellyfin.Episode, Title: "BB S01E01", SeriesTvdbID: 81189, Season: 1, Episode: 1}
)

func withBigEpisode(h *harness) {
	h.tv.series = []arr.Series{{ID: 7, TvdbID: 81189, QualityProfileID: 4}}
	h.tv.episodes[7] = []arr.EpisodeInfo{
		{ID: 70, Season: 1, Number: 1, HasFile: true, FileID: 700},
		{ID: 71, Season: 1, Number: 2, HasFile: true, FileID: 701},
	}
	h.tv.fileSizes[700] = 5 * gb
	h.tv.fileSizes[701] = 5 * gb
}

func TestBigMovieIsSwitchedAndSearched(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival}, false)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}

	h.run(t)

	if !slices.Equal(h.mv.profileSets, [][2]int{{3, mvCompact}}) || len(h.mv.searches) != 1 {
		t.Fatalf("profile sets %v, searches %v", h.mv.profileSets, h.mv.searches)
	}
	if it := h.state(t, "m1"); it.State != StateSearching || it.OldSize != 20*gb || it.CommandID != 2 {
		t.Fatalf("item = %+v", it)
	}

	// A second run must not search again while the first search is pending.
	h.mv.commandDone = false
	h.run(t)
	if len(h.mv.searches) != 1 {
		t.Fatalf("searched again: %v", h.mv.searches)
	}
}

func TestSmallOrCompactMoviesAreSkipped(t *testing.T) {
	for name, m := range map[string]*arr.MovieInfo{
		"small":   {ID: 3, QualityProfileID: 4, FileID: 30, Size: 5 * gb},
		"compact": {ID: 3, QualityProfileID: mvCompact, FileID: 30, Size: 20 * gb},
		"no file": {ID: 3, QualityProfileID: 4},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, []jellyfin.Item{arrival}, false)
			h.mv.movies[329865] = m

			h.run(t)

			if len(h.mv.searches) != 0 || len(h.mv.profileSets) != 0 {
				t.Fatalf("acted on a %s movie", name)
			}
		})
	}
}

func TestDryRunOnlyReportsCandidates(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival, pilot}, true)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
	withBigEpisode(h)

	h.run(t)

	if len(h.mv.searches)+len(h.tv.searches)+len(h.mv.profileSets)+len(h.tv.profileSets) != 0 {
		t.Fatal("dry run changed Sonarr or Radarr")
	}
	want := []Found{
		{JellyfinID: "m1", Kind: "movie", Title: "Arrival", Size: 20 * gb, Action: ActionCandidate},
		{JellyfinID: "e1", Kind: "episode", Title: "BB S01E01", Size: 5 * gb, Action: ActionCandidate},
	}
	if !slices.Equal(h.last.Found, want) {
		t.Fatalf("found = %+v", h.last.Found)
	}
	if items, _ := h.q.ListRecentItems(t.Context(), 10); len(items) != 0 {
		t.Fatalf("dry run stored items: %+v", items)
	}

	// A real run acts on the same files.
	h.dry = false
	h.run(t)
	if h.state(t, "m1").State != StateSearching || h.state(t, "e1").State != StateSearching {
		t.Fatal("real run did not search")
	}
	if len(h.last.Found) != 2 || h.last.Found[0].Action != ActionSearching {
		t.Fatalf("found = %+v", h.last.Found)
	}
}

func TestEpisodeFlipsSeriesAndSearchesOnlyThatEpisode(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{pilot}, false)
	withBigEpisode(h)

	h.run(t)

	if !slices.Equal(h.tv.profileSets, [][2]int{{7, tvCompact}}) {
		t.Fatalf("profile sets = %v", h.tv.profileSets)
	}
	if len(h.tv.searches) != 1 || !slices.Equal(h.tv.searches[0], []int{70}) {
		t.Fatalf("searches = %v", h.tv.searches)
	}
	flip, err := h.q.GetFlip(t.Context(), 7)
	if err != nil || flip.OriginalProfileID != 4 {
		t.Fatalf("flip = %+v, %v", flip, err)
	}

	// The new file arrives: the episode is done and unmonitored, and the
	// series goes back to its original profile.
	h.tv.series[0].QualityProfileID = tvCompact
	h.tv.episodes[7][0].FileID = 702
	h.tv.fileSizes[702] = 1 * gb
	h.clock = h.clock.Add(time.Hour)
	h.run(t)

	it := h.state(t, "e1")
	if it.State != StateDone || it.NewSize != 1*gb {
		t.Fatalf("item = %+v", it)
	}
	if !slices.Equal(h.tv.unmonitored, []int{70}) {
		t.Fatalf("unmonitored = %v", h.tv.unmonitored)
	}
	if last := h.tv.profileSets[len(h.tv.profileSets)-1]; last != [2]int{7, 4} {
		t.Fatalf("profile not restored: %v", h.tv.profileSets)
	}
	if _, err := h.q.GetFlip(t.Context(), 7); err == nil {
		t.Fatal("flip still recorded")
	}
}

func TestSeriesAlreadyOnCompactIsSkipped(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{pilot}, false)
	withBigEpisode(h)
	h.tv.series[0].QualityProfileID = tvCompact

	h.run(t)

	if len(h.tv.searches) != 0 {
		t.Fatal("searched a series the user already put on compact")
	}
}

func TestNoReleaseAfterSearchFinishesOrTimeout(t *testing.T) {
	t.Run("search finished with nothing queued", func(t *testing.T) {
		h := newHarness(t, []jellyfin.Item{pilot}, false)
		withBigEpisode(h)
		h.run(t)

		h.tv.commandDone = true
		h.clock = h.clock.Add(5 * time.Minute) // inside the grace period
		h.run(t)
		if h.state(t, "e1").State != StateSearching {
			t.Fatal("gave up inside the grace period")
		}

		h.clock = h.clock.Add(20 * time.Minute)
		h.run(t)
		if h.state(t, "e1").State != StateNoRelease {
			t.Fatal("want no_release")
		}
		if last := h.tv.profileSets[len(h.tv.profileSets)-1]; last != [2]int{7, 4} {
			t.Fatalf("profile not restored: %v", h.tv.profileSets)
		}
		if len(h.tv.unmonitored) != 0 {
			t.Fatal("unmonitored an episode that kept its file")
		}
	})

	t.Run("download still queued", func(t *testing.T) {
		h := newHarness(t, []jellyfin.Item{pilot}, false)
		withBigEpisode(h)
		h.run(t)

		h.tv.commandDone = true
		h.tv.queue.Episodes[70] = true
		h.clock = h.clock.Add(48 * time.Hour)
		h.run(t)
		if h.state(t, "e1").State != StateSearching {
			t.Fatal("gave up on a queued download")
		}
	})

	t.Run("timeout", func(t *testing.T) {
		h := newHarness(t, []jellyfin.Item{arrival}, false)
		h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
		h.run(t)

		h.clock = h.clock.Add(25 * time.Hour)
		h.run(t)
		if h.state(t, "m1").State != StateNoRelease {
			t.Fatal("want no_release after the timeout")
		}

		// Retried only after RetryAfter.
		h.run(t)
		if len(h.mv.searches) != 1 {
			t.Fatal("retried too early")
		}
		h.clock = h.clock.Add(8 * 24 * time.Hour)
		h.run(t)
		if len(h.mv.searches) != 2 {
			t.Fatal("did not retry after RetryAfter")
		}
	})
}

func TestCheckOnlyFollowsSearches(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{pilot}, false)
	withBigEpisode(h)

	if err := h.r.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(h.tv.searches) != 0 {
		t.Fatal("Check started a search")
	}

	h.run(t)
	h.tv.episodes[7][0].FileID = 702
	h.tv.fileSizes[702] = 1 * gb
	if err := h.r.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h.state(t, "e1").State != StateDone {
		t.Fatal("Check did not finish the replaced episode")
	}
	if last := h.tv.profileSets[len(h.tv.profileSets)-1]; last != [2]int{7, 4} {
		t.Fatalf("profile not restored: %v", h.tv.profileSets)
	}
}

func TestRunOnlyActsOnTheGivenItems(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival, pilot}, false)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
	withBigEpisode(h)

	res, err := h.r.Run(t.Context(), false, []string{"e1", "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Found) != 1 || res.Found[0].JellyfinID != "e1" {
		t.Fatalf("found = %+v", res.Found)
	}
	if len(h.mv.searches) != 0 || len(h.tv.searches) != 1 {
		t.Fatalf("movie searches %v, tv searches %v", h.mv.searches, h.tv.searches)
	}
}

func found(h *harness) []string {
	ids := []string{}
	for _, f := range h.last.Found {
		ids = append(ids, f.JellyfinID)
	}

	return ids
}

func TestFileCountsOnlyWhenAllUsersWatchedIt(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival}, true)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
	h.r.s.Users = []string{"u1", "u2"}

	h.run(t)
	if len(h.last.Found) != 0 {
		t.Fatalf("u2 did not watch the movie, found %v", found(h))
	}

	h.users["u2"] = []jellyfin.Item{arrival}
	h.run(t)
	if !slices.Equal(found(h), []string{"m1"}) {
		t.Fatalf("all users watched the movie, found %v", found(h))
	}
}

func TestTitleUsersReplaceTheDefaultUsers(t *testing.T) {
	// u1 is the default user. The movie and the series each belong to u2.
	h := newHarness(t, []jellyfin.Item{arrival}, true)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
	withBigEpisode(h)
	h.users["u2"] = []jellyfin.Item{pilot}
	for _, title := range []settings.Title{
		{Kind: settings.KindMovie, ProviderID: arrival.TmdbID},
		{Kind: settings.KindSeries, ProviderID: pilot.SeriesTvdbID},
	} {
		if err := settings.SetTitleUsers(t.Context(), h.q, title, []string{"u2"}); err != nil {
			t.Fatal(err)
		}
	}

	h.run(t)

	// u2 did not watch the movie, and u1 did not watch the episode.
	if !slices.Equal(found(h), []string{"e1"}) {
		t.Fatalf("found %v, want only the episode", found(h))
	}
}

func TestNoUsersFindsNothing(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival}, true)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
	h.r.s.Users = nil

	h.run(t)
	if len(h.last.Found) != 0 {
		t.Fatalf("found %v", found(h))
	}
}

func TestTitlesWithTheSkipTagAreNotReplaced(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival, pilot}, false)
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb, Tags: []int{8}}
	withBigEpisode(h)
	h.tv.series[0].Tags = []int{1, 6}
	h.r.s.SkipTag = "keep"
	// The same label has a different id in each app.
	h.mv.tags = map[string]int{"keep": 8}
	h.tv.tags = map[string]int{"keep": 6}

	h.run(t)
	if len(h.last.Found) != 0 || len(h.mv.searches)+len(h.tv.searches) != 0 || len(h.mv.profileSets)+len(h.tv.profileSets) != 0 {
		t.Fatalf("found %v, searches %v %v", found(h), h.mv.searches, h.tv.searches)
	}

	// Without the tag in the settings, the two are replaced.
	h.r.s.SkipTag = ""
	h.run(t)
	if !slices.Equal(found(h), []string{"m1", "e1"}) {
		t.Fatalf("found %v", found(h))
	}
}

func TestSkipTagThatAnAppDoesNotHaveSkipsNothing(t *testing.T) {
	h := newHarness(t, []jellyfin.Item{arrival}, true)
	// Tag id 0 is "no such tag". A movie with no tags must not match it.
	h.mv.movies[329865] = &arr.MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20 * gb}
	h.r.s.SkipTag = "keep"

	h.run(t)
	if !slices.Equal(found(h), []string{"m1"}) {
		t.Fatalf("found %v", found(h))
	}
}
