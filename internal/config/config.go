// Package config reads the settings from the environment.
package config

import "github.com/caarlos0/env/v11"

// Config holds the two settings that come from the environment. All the
// others are set from the settings page and stored in the database.
type Config struct {
	Addr   string `env:"ADDR" envDefault:":8080"`
	DBPath string `env:"DB_PATH" envDefault:"jellyseen.db"`
}

// Load reads the configuration from the environment.
func Load() (Config, error) {
	return env.ParseAs[Config]()
}
