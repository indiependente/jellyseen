// Package config reads the settings from the environment.
package config

import (
	"time"

	"github.com/caarlos0/env/v11"
)

// Config holds every setting. Dry run is on by default: turn it off once the
// candidate list looks right.
type Config struct {
	Addr   string `env:"ADDR" envDefault:":8080"`
	DBPath string `env:"DB_PATH" envDefault:"jellyseen.db"`

	JellyfinURL  string `env:"JELLYFIN_URL,required"`
	JellyfinKey  string `env:"JELLYFIN_API_KEY,required"`
	JellyfinUser string `env:"JELLYFIN_USER" envDefault:"jellyfin"`

	SonarrURL     string `env:"SONARR_URL,required"`
	SonarrKey     string `env:"SONARR_API_KEY,required"`
	SonarrProfile string `env:"SONARR_PROFILE" envDefault:"Compact 1080p"`

	RadarrURL     string `env:"RADARR_URL,required"`
	RadarrKey     string `env:"RADARR_API_KEY,required"`
	RadarrProfile string `env:"RADARR_PROFILE" envDefault:"Compact 1080p"`

	EpisodeMinGB float64       `env:"EPISODE_MIN_GB" envDefault:"3"`
	MovieMinGB   float64       `env:"MOVIE_MIN_GB" envDefault:"10"`
	Interval     time.Duration `env:"INTERVAL" envDefault:"6h"`
	Timeout      time.Duration `env:"SEARCH_TIMEOUT" envDefault:"24h"`
	RetryAfter   time.Duration `env:"RETRY_AFTER" envDefault:"168h"`
	DryRun       bool          `env:"DRY_RUN" envDefault:"true"`
}

// Load reads the configuration from the environment.
func Load() (Config, error) {
	return env.ParseAs[Config]()
}
