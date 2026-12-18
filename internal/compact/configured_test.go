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
		"/api/v3/movie":          []map[string]any{{"title": "the Matrix", "tmdbId": 603}, {"title": "Arrival", "tmdbId": 329865}},
		"/api/v3/series":         []map[string]any{{"id": 7, "title": "Breaking Bad", "tvdbId": 81189}},
	})
	jf, _ := fakeService(t, map[string]any{
		"/Users": []map[string]string{{"Id": "u1", "Name": "anna"}},
		"/Items": map[string]any{"Items": []any{}},
	})

	v := settings.Defaults()
	v.JellyfinURL, v.JellyfinKey, v.JellyfinUsers = jf.URL, "k", []string{"u1"}
	v.SonarrURL, v.SonarrKey = arrApp.URL, "k"
	v.RadarrURL, v.RadarrKey = arrApp.URL, "k"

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

	v.SonarrProfile = "Missing"
	if err := settings.Save(t.Context(), q, v); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(t.Context(), true, nil); err == nil {
		t.Fatal("the next run must use the new settings and fail on the missing profile")
	}
}

func TestServices(t *testing.T) {
	v, _ := configuredSettings(t)
	svc := NewServices(http.DefaultClient)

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
		{Kind: settings.KindMovie, ProviderID: 329865, Name: "Arrival"},
		{Kind: settings.KindSeries, ProviderID: 81189, Name: "Breaking Bad"},
		{Kind: settings.KindMovie, ProviderID: 603, Name: "the Matrix"},
	}
	if !slices.Equal(titles, want) {
		t.Fatalf("titles = %+v", titles)
	}

	// The connections can be checked before a user is selected.
	v.JellyfinUsers = nil
	if err := svc.Verify(t.Context(), v); err != nil {
		t.Fatalf("no user yet: %v", err)
	}
	v.JellyfinUsers = []string{"gone"}
	if err := svc.Verify(t.Context(), v); err == nil {
		t.Fatal("want an error for a user that Jellyfin does not have")
	}
}
