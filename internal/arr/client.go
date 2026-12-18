// Package arr calls the parts of the Sonarr and Radarr v3 APIs that jellyseen
// needs. Both apps share one client: the endpoints never overlap.
package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Client talks to one Sonarr or Radarr instance.
type Client struct {
	base string
	key  string
	http *http.Client
}

// New returns a client for the app at base, authenticated with key.
func New(base, key string, hc *http.Client) *Client {
	return &Client{base: strings.TrimRight(base, "/"), key: key, http: hc}
}

// Series is a Sonarr series.
type Series struct {
	ID               int    `json:"id"`
	Title            string `json:"title"`
	TvdbID           int    `json:"tvdbId"`
	QualityProfileID int    `json:"qualityProfileId"`
	Tags             []int  `json:"tags"`
	Poster           Poster `json:"images"`
}

// MovieTitle names a Radarr movie.
type MovieTitle struct {
	Title  string `json:"title"`
	TmdbID int    `json:"tmdbId"`
	Tags   []int  `json:"tags"`
	Poster Poster `json:"images"`
}

// Poster is the public URL of the poster of a movie or a series, or "" when
// there is none. It is read from the "images" list of the app. The URL points
// at TMDB or TheTVDB, so the browser needs no API key.
type Poster string

// UnmarshalJSON picks the poster from the images. A TMDB poster is asked in a
// small size: the original is some megabytes.
func (p *Poster) UnmarshalJSON(b []byte) error {
	var images []struct {
		CoverType string `json:"coverType"`
		RemoteURL string `json:"remoteUrl"`
	}
	if err := json.Unmarshal(b, &images); err != nil {
		return err
	}
	for _, i := range images {
		if i.CoverType == "poster" {
			*p = Poster(strings.Replace(i.RemoteURL, "image.tmdb.org/t/p/original/", "image.tmdb.org/t/p/w342/", 1))

			break
		}
	}

	return nil
}

// EpisodeInfo is a Sonarr episode.
type EpisodeInfo struct {
	ID      int  `json:"id"`
	Season  int  `json:"seasonNumber"`
	Number  int  `json:"episodeNumber"`
	HasFile bool `json:"hasFile"`
	FileID  int  `json:"episodeFileId"`
}

// MovieInfo is a Radarr movie with its file.
type MovieInfo struct {
	ID               int
	QualityProfileID int
	FileID           int
	Size             int64
	Tags             []int
}

// Queue holds the episodes and movies with a download in progress.
type Queue struct {
	Episodes map[int]bool
	Movies   map[int]bool
}

// Profile is a quality profile.
type Profile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Profiles returns the quality profiles of the app.
func (c *Client) Profiles(ctx context.Context) ([]Profile, error) {
	var out []Profile

	return out, c.do(ctx, http.MethodGet, "/api/v3/qualityprofile", nil, &out)
}

// TagID returns the id of the tag with the given label, or 0 when the app
// has no such tag. A real tag id is never 0.
func (c *Client) TagID(ctx context.Context, label string) (int, error) {
	var tags []struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v3/tag", nil, &tags); err != nil {
		return 0, err
	}
	for _, t := range tags {
		if strings.EqualFold(t.Label, label) {
			return t.ID, nil
		}
	}

	return 0, nil
}

// Series returns every Sonarr series.
func (c *Client) Series(ctx context.Context) ([]Series, error) {
	var out []Series

	return out, c.do(ctx, http.MethodGet, "/api/v3/series", nil, &out)
}

// Episodes returns the episodes of a Sonarr series.
func (c *Client) Episodes(ctx context.Context, seriesID int) ([]EpisodeInfo, error) {
	var out []EpisodeInfo

	return out, c.do(ctx, http.MethodGet, "/api/v3/episode?seriesId="+strconv.Itoa(seriesID), nil, &out)
}

// Episode returns one Sonarr episode.
func (c *Client) Episode(ctx context.Context, id int) (EpisodeInfo, error) {
	var out EpisodeInfo

	return out, c.do(ctx, http.MethodGet, "/api/v3/episode/"+strconv.Itoa(id), nil, &out)
}

// EpisodeFileSize returns the size in bytes of a Sonarr episode file.
func (c *Client) EpisodeFileSize(ctx context.Context, fileID int) (int64, error) {
	var f struct {
		Size int64 `json:"size"`
	}

	return f.Size, c.do(ctx, http.MethodGet, "/api/v3/episodefile/"+strconv.Itoa(fileID), nil, &f)
}

// SetSeriesProfile moves a Sonarr series to another quality profile.
func (c *Client) SetSeriesProfile(ctx context.Context, seriesID, profileID int) error {
	body := struct {
		SeriesIDs []int `json:"seriesIds"`
		ProfileID int   `json:"qualityProfileId"`
	}{[]int{seriesID}, profileID}

	return c.do(ctx, http.MethodPut, "/api/v3/series/editor", body, nil)
}

// SearchEpisodes starts a Sonarr search for the given episodes only and
// returns the command id.
func (c *Client) SearchEpisodes(ctx context.Context, episodeIDs []int) (int, error) {
	return c.command(ctx, struct {
		Name       string `json:"name"`
		EpisodeIDs []int  `json:"episodeIds"`
	}{"EpisodeSearch", episodeIDs})
}

// UnmonitorEpisodes stops Sonarr from upgrading the given episodes again.
func (c *Client) UnmonitorEpisodes(ctx context.Context, episodeIDs []int) error {
	body := struct {
		EpisodeIDs []int `json:"episodeIds"`
		Monitored  bool  `json:"monitored"`
	}{episodeIDs, false}

	return c.do(ctx, http.MethodPut, "/api/v3/episode/monitor", body, nil)
}

type apiMovie struct {
	ID               int   `json:"id"`
	QualityProfileID int   `json:"qualityProfileId"`
	Tags             []int `json:"tags"`
	HasFile          bool  `json:"hasFile"`
	MovieFile        struct {
		ID   int   `json:"id"`
		Size int64 `json:"size"`
	} `json:"movieFile"`
}

func (m apiMovie) info() *MovieInfo {
	info := &MovieInfo{ID: m.ID, QualityProfileID: m.QualityProfileID, Tags: m.Tags}
	if m.HasFile {
		info.FileID, info.Size = m.MovieFile.ID, m.MovieFile.Size
	}

	return info
}

// MovieByTmdb returns the Radarr movie with the given TMDB id, or nil when
// Radarr does not have it.
func (c *Client) MovieByTmdb(ctx context.Context, tmdbID int) (*MovieInfo, error) {
	var out []apiMovie
	if err := c.do(ctx, http.MethodGet, "/api/v3/movie?tmdbId="+strconv.Itoa(tmdbID), nil, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}

	return out[0].info(), nil
}

// Movies returns the title of every Radarr movie.
func (c *Client) Movies(ctx context.Context) ([]MovieTitle, error) {
	var out []MovieTitle

	return out, c.do(ctx, http.MethodGet, "/api/v3/movie", nil, &out)
}

// Movie returns one Radarr movie.
func (c *Client) Movie(ctx context.Context, id int) (*MovieInfo, error) {
	var out apiMovie
	if err := c.do(ctx, http.MethodGet, "/api/v3/movie/"+strconv.Itoa(id), nil, &out); err != nil {
		return nil, err
	}

	return out.info(), nil
}

// SetMovieProfile moves a Radarr movie to another quality profile.
func (c *Client) SetMovieProfile(ctx context.Context, movieID, profileID int) error {
	body := struct {
		MovieIDs  []int `json:"movieIds"`
		ProfileID int   `json:"qualityProfileId"`
	}{[]int{movieID}, profileID}

	return c.do(ctx, http.MethodPut, "/api/v3/movie/editor", body, nil)
}

// SearchMovie starts a Radarr search for one movie and returns the command id.
func (c *Client) SearchMovie(ctx context.Context, movieID int) (int, error) {
	return c.command(ctx, struct {
		Name     string `json:"name"`
		MovieIDs []int  `json:"movieIds"`
	}{"MoviesSearch", []int{movieID}})
}

// CommandDone reports whether a command has finished, with any outcome.
func (c *Client) CommandDone(ctx context.Context, id int) (bool, error) {
	var cmd struct {
		Status string `json:"status"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v3/command/"+strconv.Itoa(id), nil, &cmd); err != nil {
		return false, err
	}
	switch cmd.Status {
	case "completed", "failed", "aborted", "cancelled", "orphaned":
		return true, nil
	}

	return false, nil
}

// Queue returns the episodes and movies that have a download in progress.
func (c *Client) Queue(ctx context.Context) (Queue, error) {
	var res struct {
		Records []struct {
			EpisodeID int `json:"episodeId"`
			MovieID   int `json:"movieId"`
		} `json:"records"`
	}
	q := Queue{Episodes: map[int]bool{}, Movies: map[int]bool{}}
	if err := c.do(ctx, http.MethodGet, "/api/v3/queue?pageSize=1000", nil, &res); err != nil {
		return q, err
	}
	for _, r := range res.Records {
		if r.EpisodeID != 0 {
			q.Episodes[r.EpisodeID] = true
		}
		if r.MovieID != 0 {
			q.Movies[r.MovieID] = true
		}
	}

	return q, nil
}

func (c *Client) command(ctx context.Context, body any) (int, error) {
	var out struct {
		ID int `json:"id"`
	}

	return out.ID, c.do(ctx, http.MethodPost, "/api/v3/command", body, &out)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Api-Key", c.key)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out == nil {
		return nil
	}

	return json.NewDecoder(resp.Body).Decode(out)
}
