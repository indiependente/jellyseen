package arr

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// recorder serves canned JSON per "METHOD path" and keeps the request bodies.
type recorder struct {
	t      *testing.T
	routes map[string]string
	bodies map[string]string
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Api-Key") != "key" {
		http.Error(w, "no key", http.StatusUnauthorized)

		return
	}
	k := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		k += "?" + r.URL.RawQuery
	}
	b, _ := io.ReadAll(r.Body)
	rec.bodies[k] = strings.TrimSpace(string(b))
	resp, ok := rec.routes[k]
	if !ok {
		rec.t.Errorf("unexpected request %s", k)
		http.NotFound(w, r)

		return
	}
	_, _ = io.WriteString(w, resp)
}

func newServer(t *testing.T, routes map[string]string) (*recorder, *Client) {
	t.Helper()
	rec := &recorder{t: t, routes: routes, bodies: map[string]string{}}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)

	return rec, New(srv.URL, "key", srv.Client())
}

func TestProfiles(t *testing.T) {
	_, c := newServer(t, map[string]string{
		"GET /api/v3/qualityprofile": `[{"id":4,"name":"HD-1080p"},{"id":10,"name":"Compact 1080p"}]`,
	})

	got, err := c.Profiles(t.Context())
	if err != nil || len(got) != 2 || got[1] != (Profile{ID: 10, Name: "Compact 1080p"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestSonarrCalls(t *testing.T) {
	rec, c := newServer(t, map[string]string{
		"GET /api/v3/series":              `[{"id":7,"tvdbId":81189,"qualityProfileId":4,"tags":[2,5]}]`,
		"GET /api/v3/episode?seriesId=7":  `[{"id":70,"seasonNumber":1,"episodeNumber":2,"hasFile":true,"episodeFileId":700}]`,
		"GET /api/v3/episodefile/700":     `{"id":700,"size":5000000000}`,
		"PUT /api/v3/series/editor":       `[]`,
		"POST /api/v3/command":            `{"id":99}`,
		"PUT /api/v3/episode/monitor":     `[]`,
		"GET /api/v3/command/99":          `{"id":99,"status":"completed"}`,
		"GET /api/v3/queue?pageSize=1000": `{"records":[{"episodeId":70},{"movieId":3}]}`,
	})
	ctx := t.Context()

	series, err := c.Series(ctx)
	if err != nil || len(series) != 1 || !reflect.DeepEqual(series[0], Series{ID: 7, TvdbID: 81189, QualityProfileID: 4, Tags: []int{2, 5}}) {
		t.Fatalf("series = %+v, %v", series, err)
	}
	eps, err := c.Episodes(ctx, 7)
	if err != nil || eps[0] != (EpisodeInfo{ID: 70, Season: 1, Number: 2, HasFile: true, FileID: 700}) {
		t.Fatalf("episodes = %+v, %v", eps, err)
	}
	size, err := c.EpisodeFileSize(ctx, 700)
	if err != nil || size != 5000000000 {
		t.Fatalf("size = %d, %v", size, err)
	}

	if err := c.SetSeriesProfile(ctx, 7, 10); err != nil {
		t.Fatal(err)
	}
	if got := rec.bodies["PUT /api/v3/series/editor"]; got != `{"seriesIds":[7],"qualityProfileId":10}` {
		t.Errorf("editor body = %s", got)
	}

	id, err := c.SearchEpisodes(ctx, []int{70})
	if err != nil || id != 99 {
		t.Fatalf("command = %d, %v", id, err)
	}
	if got := rec.bodies["POST /api/v3/command"]; got != `{"name":"EpisodeSearch","episodeIds":[70]}` {
		t.Errorf("command body = %s", got)
	}

	if err := c.UnmonitorEpisodes(ctx, []int{70}); err != nil {
		t.Fatal(err)
	}
	if got := rec.bodies["PUT /api/v3/episode/monitor"]; got != `{"episodeIds":[70],"monitored":false}` {
		t.Errorf("monitor body = %s", got)
	}

	done, err := c.CommandDone(ctx, 99)
	if err != nil || !done {
		t.Fatalf("done = %v, %v", done, err)
	}

	q, err := c.Queue(ctx)
	if err != nil || !q.Episodes[70] || !q.Movies[3] {
		t.Fatalf("queue = %+v, %v", q, err)
	}
}

func TestRadarrCalls(t *testing.T) {
	rec, c := newServer(t, map[string]string{
		"GET /api/v3/movie?tmdbId=329865": `[{"id":3,"qualityProfileId":4,"tags":[5],"hasFile":true,"movieFile":{"id":30,"size":20000000000}}]`,
		"GET /api/v3/movie/3":             `{"id":3,"qualityProfileId":25,"hasFile":true,"movieFile":{"id":31,"size":6000000000}}`,
		"PUT /api/v3/movie/editor":        `[]`,
		"POST /api/v3/command":            `{"id":5}`,
	})
	ctx := t.Context()

	m, err := c.MovieByTmdb(ctx, 329865)
	if err != nil || m == nil || !reflect.DeepEqual(*m, MovieInfo{ID: 3, QualityProfileID: 4, FileID: 30, Size: 20000000000, Tags: []int{5}}) {
		t.Fatalf("movie = %+v, %v", m, err)
	}
	m, err = c.Movie(ctx, 3)
	if err != nil || m.FileID != 31 || m.Size != 6000000000 {
		t.Fatalf("movie = %+v, %v", m, err)
	}
	if err := c.SetMovieProfile(ctx, 3, 25); err != nil {
		t.Fatal(err)
	}
	if got := rec.bodies["PUT /api/v3/movie/editor"]; got != `{"movieIds":[3],"qualityProfileId":25}` {
		t.Errorf("editor body = %s", got)
	}
	if id, err := c.SearchMovie(ctx, 3); err != nil || id != 5 {
		t.Fatalf("command = %d, %v", id, err)
	}
	if got := rec.bodies["POST /api/v3/command"]; got != `{"name":"MoviesSearch","movieIds":[3]}` {
		t.Errorf("command body = %s", got)
	}
}

func TestMovieByTmdbMissing(t *testing.T) {
	_, c := newServer(t, map[string]string{"GET /api/v3/movie?tmdbId=1": `[]`})

	m, err := c.MovieByTmdb(t.Context(), 1)
	if err != nil || m != nil {
		t.Fatalf("got %+v, %v; want nil, nil", m, err)
	}
}

func TestTitles(t *testing.T) {
	_, c := newServer(t, map[string]string{
		"GET /api/v3/movie": `[{"id":3,"title":"Arrival","tmdbId":329865,"images":[
			{"coverType":"fanart","remoteUrl":"https://image.tmdb.org/t/p/original/fan.jpg"},
			{"coverType":"poster","remoteUrl":"https://image.tmdb.org/t/p/original/arrival.jpg"}]}]`,
		"GET /api/v3/series": `[{"id":7,"title":"Breaking Bad","tvdbId":81189,"qualityProfileId":4,"images":[
			{"coverType":"poster","remoteUrl":"https://artworks.thetvdb.com/banners/posters/81189-10.jpg"}]},
			{"id":8,"title":"No Art","tvdbId":1}]`,
	})

	movies, err := c.Movies(t.Context())
	if err != nil || len(movies) != 1 || movies[0].Title != "Arrival" || movies[0].TmdbID != 329865 {
		t.Fatalf("movies = %+v, %v", movies, err)
	}
	// A TMDB poster comes in a size that fits a grid, not the original.
	if got := movies[0].Poster; got != "https://image.tmdb.org/t/p/w342/arrival.jpg" {
		t.Fatalf("movie poster = %q", got)
	}
	series, err := c.Series(t.Context())
	if err != nil || len(series) != 2 || series[0].Title != "Breaking Bad" {
		t.Fatalf("series = %+v, %v", series, err)
	}
	if got := series[0].Poster; got != "https://artworks.thetvdb.com/banners/posters/81189-10.jpg" {
		t.Fatalf("series poster = %q", got)
	}
	if got := series[1].Poster; got != "" {
		t.Fatalf("poster of a series with no image = %q", got)
	}
}

func TestTagID(t *testing.T) {
	_, c := newServer(t, map[string]string{"GET /api/v3/tag": `[{"id":2,"label":"anime"},{"id":5,"label":"keep"}]`})

	id, err := c.TagID(t.Context(), "Keep")
	if err != nil || id != 5 {
		t.Fatalf("got %d, %v; want 5", id, err)
	}
	// A tag that the app does not have is not an error: no title has it.
	if id, err = c.TagID(t.Context(), "missing"); err != nil || id != 0 {
		t.Fatalf("missing tag: got %d, %v; want 0", id, err)
	}
}
