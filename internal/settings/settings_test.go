package settings

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/indiependente/jellyseen/internal/store"
)

func newQueries(t *testing.T) *store.Queries {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return store.New(conn)
}

func complete() Values {
	v := Defaults()
	v.JellyfinURL, v.JellyfinKey, v.JellyfinUser = "http://jellyfin:8096", "jk", "anna"
	v.SonarrURL, v.SonarrKey = "http://sonarr:8989", "sk"
	v.RadarrURL, v.RadarrKey = "http://radarr:7878", "rk"

	return v
}

func TestLoadReturnsDefaultsOnFirstLaunch(t *testing.T) {
	v, err := Load(t.Context(), newQueries(t))
	if err != nil {
		t.Fatal(err)
	}
	if v != Defaults() {
		t.Fatalf("got %+v, want the defaults", v)
	}
	if v.EpisodeMinGB != 3 || v.MovieMinGB != 10 || v.SearchTimeout != 24*time.Hour || v.RetryAfter != 168*time.Hour {
		t.Fatalf("defaults = %+v", v)
	}
	if v.Configured() {
		t.Fatal("the defaults must not count as configured")
	}
}

func TestSaveThenLoad(t *testing.T) {
	q := newQueries(t)
	want := complete()
	if err := Save(t.Context(), q, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if !got.Configured() {
		t.Fatal("complete settings must count as configured")
	}
}

func TestValidate(t *testing.T) {
	tests := map[string]func(*Values){
		"missing url":      func(v *Values) { v.SonarrURL = "" },
		"url without host": func(v *Values) { v.RadarrURL = "radarr" },
		"missing key":      func(v *Values) { v.JellyfinKey = "" },
		"missing user":     func(v *Values) { v.JellyfinUser = "" },
		"missing profile":  func(v *Values) { v.RadarrProfile = "" },
		"negative size":    func(v *Values) { v.MovieMinGB = -1 },
		"zero timeout":     func(v *Values) { v.SearchTimeout = 0 },
		"negative retry":   func(v *Values) { v.RetryAfter = -time.Hour },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			v := complete()
			change(&v)
			if err := v.Validate(); err == nil {
				t.Fatal("want an error")
			}
		})
	}
	if err := complete().Validate(); err != nil {
		t.Fatalf("complete settings: %v", err)
	}
}
