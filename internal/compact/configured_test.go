package compact

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/notify"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

// fakeService serves the JSON in routes, by path, and records the methods.
func fakeService(t *testing.T, routes map[string]any) (*httptest.Server, *[]string) {
	t.Helper()
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		body, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)

			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)

	return srv, &methods
}

func configuredSettings(t *testing.T) (settings.Values, *[]string) {
	t.Helper()
	arrApp, methods := fakeService(t, map[string]any{
		"/api/v3/qualityprofile": []map[string]any{{"id": 7, "name": "Compact 1080p"}},
		"/api/v3/movie":          []map[string]any{{"title": "the Matrix", "tmdbId": 603}, {"title": "Arrival", "tmdbId": 329865, "images": []map[string]string{{"coverType": "poster", "remoteUrl": "https://image.tmdb.org/t/p/original/a.jpg"}}}},
		"/api/v3/series":         []map[string]any{{"id": 7, "title": "Breaking Bad", "tvdbId": 81189, "tags": []int{5}}},
		"/api/v3/tag":            []map[string]any{{"id": 5, "label": "keep"}},
	})
	jf, _ := fakeService(t, map[string]any{
		"/Users": []map[string]string{{"Id": "u1", "Name": "anna"}},
		"/Items": map[string]any{"Items": []any{}},
	})

	v := settings.Defaults()
	v.JellyfinURL, v.JellyfinKey, v.JellyfinUsers = jf.URL, "k", []string{"u1"}
	v.SonarrURL, v.SonarrKey, v.SonarrProfileID = arrApp.URL, "k", 7
	v.RadarrURL, v.RadarrKey, v.RadarrProfileID = arrApp.URL, "k", 7

	return v, methods
}

func newConfigured(t *testing.T) (*Configured, *store.Queries) {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := store.New(conn)

	return NewConfigured(q, http.DefaultClient, slog.New(slog.NewTextHandler(io.Discard, nil))), q
}

func TestConfiguredBeforeSetup(t *testing.T) {
	c, _ := newConfigured(t)

	if _, err := c.Run(t.Context(), true, nil); !errors.Is(err, settings.ErrNotConfigured) {
		t.Fatalf("Run: got %v, want ErrNotConfigured", err)
	}
	if err := c.Check(t.Context()); err != nil {
		t.Fatalf("Check before setup must do nothing, got %v", err)
	}
}

func TestConfiguredUsesSavedSettings(t *testing.T) {
	c, q := newConfigured(t)
	v, methods := configuredSettings(t)
	if err := settings.Save(t.Context(), q, v); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Run(t.Context(), true, nil); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	for _, m := range *methods {
		if m != http.MethodGet {
			t.Fatalf("a dry run must only read, got %s", m)
		}
	}

	v.SonarrProfileID = 0
	if err := settings.Save(t.Context(), q, v); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(t.Context(), true, nil); !errors.Is(err, settings.ErrNotConfigured) {
		t.Fatalf("the next run must use the new settings, got %v", err)
	}
}

func TestServices(t *testing.T) {
	v, _ := configuredSettings(t)
	svc := NewServices(http.DefaultClient, notify.Telegram{})

	if err := svc.Verify(t.Context(), v); err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	users, err := svc.Users(t.Context(), v)
	if err != nil || len(users) != 1 || users[0].Name != "anna" {
		t.Fatalf("users = %+v, %v", users, err)
	}
	titles, err := svc.Titles(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	want := []LibraryTitle{
		{Kind: settings.KindMovie, ProviderID: 329865, Name: "Arrival", Poster: "https://image.tmdb.org/t/p/w342/a.jpg"},
		{Kind: settings.KindSeries, ProviderID: 81189, Name: "Breaking Bad"},
		{Kind: settings.KindMovie, ProviderID: 603, Name: "the Matrix"},
	}
	if !slices.Equal(titles, want) {
		t.Fatalf("titles = %+v", titles)
	}

	// With a skip tag, the library knows which titles are never replaced.
	v.SkipTag = "keep"
	if titles, err = svc.Titles(t.Context(), v); err != nil || titles[0].Skipped || !titles[1].Skipped || titles[2].Skipped {
		t.Fatalf("skipped titles = %+v, %v", titles, err)
	}

	tv, movies, err := svc.Profiles(t.Context(), v)
	if err != nil || len(tv) != 1 || len(movies) != 1 || tv[0] != (arr.Profile{ID: 7, Name: "Compact 1080p"}) {
		t.Fatalf("profiles = %+v, %+v, %v", tv, movies, err)
	}

	// The connections can be checked before a user or a profile is selected.
	v.JellyfinUsers, v.SonarrProfileID, v.RadarrProfileID = nil, 0, 0
	if err := svc.Verify(t.Context(), v); err != nil {
		t.Fatalf("no selection yet: %v", err)
	}
	v.RadarrProfileID = 99
	if err := svc.Verify(t.Context(), v); err == nil {
		t.Fatal("want an error for a profile that Radarr does not have")
	}
	v.RadarrProfileID = 7
	v.JellyfinUsers = []string{"gone"}
	if err := svc.Verify(t.Context(), v); err == nil {
		t.Fatal("want an error for a user that Jellyfin does not have")
	}
}
