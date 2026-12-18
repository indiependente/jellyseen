package jellyfin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPlayedItems(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != `MediaBrowser Token="key"` {
			http.Error(w, "no token", http.StatusUnauthorized)

			return
		}
		switch r.URL.Path {
		case "/Users":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "u1", "Name": "other"}, {"Id": "u2", "Name": "jellyfin"}})
		case "/Items":
			q := r.URL.Query()
			if q.Get("ids") == "s1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
					{"Id": "s1", "ProviderIds": map[string]string{"Tvdb": "81189"}},
				}})

				return
			}
			if q.Get("userId") != "u2" || q.Get("IsPlayed") != "true" {
				t.Errorf("unexpected query %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
				{"Id": "m1", "Type": "Movie", "Name": "Arrival", "ProviderIds": map[string]string{"Tmdb": "329865"}},
				{"Id": "e1", "Type": "Episode", "Name": "Pilot", "SeriesName": "Breaking Bad", "SeriesId": "s1", "ParentIndexNumber": 1, "IndexNumber": 1},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "key", srv.Client())
	users, err := c.Users(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[1] != (User{ID: "u2", Name: "jellyfin"}) {
		t.Fatalf("users = %+v", users)
	}
	items, err := c.PlayedItems(t.Context(), "u2")
	if err != nil {
		t.Fatal(err)
	}

	want := []Item{
		{ID: "m1", Kind: Movie, Title: "Arrival", TmdbID: 329865},
		{ID: "e1", Kind: Episode, Title: "Breaking Bad S01E01 Pilot", SeriesTvdbID: 81189, Season: 1, Episode: 1},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items, want %d: %+v", len(items), len(want), items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, items[i], want[i])
		}
	}
}

func TestPlayedItemsFailsOnAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	if _, err := New(srv.URL, "key", srv.Client()).PlayedItems(t.Context(), "gone"); err == nil {
		t.Fatal("want an error for a user that Jellyfin does not have")
	}
}
