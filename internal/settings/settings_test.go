package settings

import (
	"path/filepath"
	"reflect"
	"slices"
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
	v.JellyfinURL, v.JellyfinKey, v.JellyfinUsers = "http://jellyfin:8096", "jk", []string{"u1", "u2"}
	v.SonarrURL, v.SonarrKey, v.SonarrProfileID = "http://sonarr:8989", "sk", 10
	v.RadarrURL, v.RadarrKey, v.RadarrProfileID = "http://radarr:7878", "rk", 25

	return v
}

func TestLoadReturnsDefaultsOnFirstLaunch(t *testing.T) {
	v, err := Load(t.Context(), newQueries(t))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v, Defaults()) {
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
	if !reflect.DeepEqual(got, want) {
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
		"negative size":    func(v *Values) { v.MovieMinGB = -1 },
		"telegram no chat": func(v *Values) { v.TelegramToken = "t" },
		"telegram no bot":  func(v *Values) { v.TelegramChatID = "-100" },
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

func TestConfiguredNeedsAUserAndTheTwoProfiles(t *testing.T) {
	for name, change := range map[string]func(*Values){
		"no user":           func(v *Values) { v.JellyfinUsers = nil },
		"no sonarr profile": func(v *Values) { v.SonarrProfileID = 0 },
		"no radarr profile": func(v *Values) { v.RadarrProfileID = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			v := complete()
			change(&v)
			if err := v.Validate(); err != nil {
				t.Fatalf("the connections can be saved first: %v", err)
			}
			if v.Configured() {
				t.Fatal("must not count as configured")
			}
		})
	}
}

func TestTitleUsers(t *testing.T) {
	q := newQueries(t)
	ctx := t.Context()
	movie := Title{Kind: KindMovie, ProviderID: 329865}
	series := Title{Kind: KindSeries, ProviderID: 81189}

	for title, users := range map[Title][]string{movie: {"u1"}, series: {"u1", "u2"}} {
		if err := SetTitleUsers(ctx, q, title, users); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetTitleUsers(ctx, q, movie, []string{"u2"}); err != nil {
		t.Fatal(err)
	}
	got, err := TitleUsers(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Equal(got[movie], []string{"u2"}) || !slices.Equal(got[series], []string{"u1", "u2"}) {
		t.Fatalf("got %v", got)
	}

	// An empty selection removes the override.
	if err := SetTitleUsers(ctx, q, movie, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ = TitleUsers(ctx, q); len(got) != 1 {
		t.Fatalf("after the delete: %v", got)
	}
}
