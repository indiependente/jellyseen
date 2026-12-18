package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	for _, k := range []string{"JELLYFIN_URL", "JELLYFIN_API_KEY", "SONARR_URL", "SONARR_API_KEY", "RADARR_URL", "RADARR_API_KEY"} {
		t.Setenv(k, "x")
	}

	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.JellyfinUser != "jellyfin" || c.EpisodeMinGB != 3 || c.MovieMinGB != 10 ||
		c.Interval != 6*time.Hour || !c.DryRun || c.SonarrProfile != "Compact 1080p" {
		t.Fatalf("defaults = %+v", c)
	}
}

func TestLoadRequiresKeys(t *testing.T) {
	if _, err := Load(); err == nil {
		t.Fatal("want an error without the required settings")
	}
}
