// Package jellyfin reads what a Jellyfin user has watched.
package jellyfin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Kind tells a movie from an episode.
type Kind string

// Kinds of watched items.
const (
	Movie   Kind = "movie"
	Episode Kind = "episode"
)

// Item is a movie or an episode the user has watched.
type Item struct {
	ID           string
	Kind         Kind
	Title        string
	TmdbID       int // movies
	SeriesTvdbID int // episodes
	Season       int
	Episode      int
}

// Client talks to the Jellyfin API with an API key.
type Client struct {
	base string
	key  string
	user string
	http *http.Client
}

// New returns a client that reads the watched items of the named user.
func New(base, key, user string, hc *http.Client) *Client {
	return &Client{base: strings.TrimRight(base, "/"), key: key, user: user, http: hc}
}

type apiItem struct {
	ID                string            `json:"Id"`
	Type              string            `json:"Type"`
	Name              string            `json:"Name"`
	SeriesName        string            `json:"SeriesName"`
	SeriesID          string            `json:"SeriesId"`
	ParentIndexNumber int               `json:"ParentIndexNumber"`
	IndexNumber       int               `json:"IndexNumber"`
	ProviderIDs       map[string]string `json:"ProviderIds"`
}

// PlayedItems returns every movie and episode the user has marked as played.
func (c *Client) PlayedItems(ctx context.Context) ([]Item, error) {
	userID, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}

	q := url.Values{
		"userId":           {userID},
		"IsPlayed":         {"true"},
		"Recursive":        {"true"},
		"IncludeItemTypes": {"Movie,Episode"},
		"Fields":           {"ProviderIds"},
	}
	var res struct{ Items []apiItem }
	if err := c.get(ctx, "/Items", q, &res); err != nil {
		return nil, err
	}

	tvdb, err := c.seriesTvdbIDs(ctx, res.Items)
	if err != nil {
		return nil, err
	}

	items := make([]Item, 0, len(res.Items))
	for _, it := range res.Items {
		switch it.Type {
		case "Movie":
			items = append(items, Item{ID: it.ID, Kind: Movie, Title: it.Name, TmdbID: atoi(it.ProviderIDs["Tmdb"])})
		case "Episode":
			items = append(items, Item{
				ID:           it.ID,
				Kind:         Episode,
				Title:        fmt.Sprintf("%s S%02dE%02d %s", it.SeriesName, it.ParentIndexNumber, it.IndexNumber, it.Name),
				SeriesTvdbID: tvdb[it.SeriesID],
				Season:       it.ParentIndexNumber,
				Episode:      it.IndexNumber,
			})
		}
	}

	return items, nil
}

// seriesTvdbIDs looks up the TVDB id of every series the episodes belong to,
// in one request.
func (c *Client) seriesTvdbIDs(ctx context.Context, items []apiItem) (map[string]int, error) {
	seen := map[string]bool{}
	var ids []string
	for _, it := range items {
		if it.Type == "Episode" && it.SeriesID != "" && !seen[it.SeriesID] {
			seen[it.SeriesID] = true
			ids = append(ids, it.SeriesID)
		}
	}
	out := map[string]int{}
	if len(ids) == 0 {
		return out, nil
	}

	var res struct{ Items []apiItem }
	q := url.Values{"ids": {strings.Join(ids, ",")}, "Fields": {"ProviderIds"}}
	if err := c.get(ctx, "/Items", q, &res); err != nil {
		return nil, err
	}
	for _, it := range res.Items {
		out[it.ID] = atoi(it.ProviderIDs["Tvdb"])
	}

	return out, nil
}

// UserID returns the id of the configured user.
func (c *Client) UserID(ctx context.Context) (string, error) {
	var users []struct{ ID, Name string }
	if err := c.get(ctx, "/Users", nil, &users); err != nil {
		return "", err
	}
	for _, u := range users {
		if strings.EqualFold(u.Name, c.user) {
			return u.ID, nil
		}
	}

	return "", fmt.Errorf("jellyfin user %q not found", c.user)
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", `MediaBrowser Token="`+c.key+`"`)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("jellyfin %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jellyfin %s: %s", path, resp.Status)
	}

	return json.NewDecoder(resp.Body).Decode(out)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)

	return n
}
