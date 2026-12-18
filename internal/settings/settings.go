// Package settings holds the options that the settings page changes. They are
// stored in the database, so a change applies to the next job with no restart.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/indiependente/jellyseen/internal/store"
)

const key = "config"

// ErrNotConfigured means that the settings page was not completed yet.
var ErrNotConfigured = errors.New("jellyseen is not configured: open the settings page")

// Values are the settings.
type Values struct {
	JellyfinURL string
	JellyfinKey string
	// JellyfinUsers holds the ids of the default users. A file counts as
	// watched when each user of its title watched it.
	JellyfinUsers []string

	SonarrURL       string
	SonarrKey       string
	SonarrProfileID int // id of the compact quality profile for TV shows

	RadarrURL       string
	RadarrKey       string
	RadarrProfileID int // id of the compact quality profile for movies

	EpisodeMinGB  float64
	MovieMinGB    float64
	SearchTimeout time.Duration // give up on a search after this long
	RetryAfter    time.Duration // search again for an item that had no release

	// SkipTag is the label of a Radarr and Sonarr tag. A movie or a series
	// with this tag is never replaced. Empty: no title is skipped.
	SkipTag string

	// TelegramToken is the token of a Telegram bot, and TelegramChatID is
	// the chat that gets the result of each job. Both empty: no message.
	TelegramToken  string
	TelegramChatID string
}

// TelegramOn reports whether the results of the jobs go to Telegram.
func (v Values) TelegramOn() bool { return v.TelegramToken != "" && v.TelegramChatID != "" }

// Defaults returns the settings of a first launch. The URLs, the keys, the
// users and the quality profiles are empty.
func Defaults() Values {
	return Values{
		EpisodeMinGB:  3,
		MovieMinGB:    10,
		SearchTimeout: 24 * time.Hour,
		RetryAfter:    7 * 24 * time.Hour,
	}
}

// Load returns the stored settings, or the defaults on a first launch.
func Load(ctx context.Context, q *store.Queries) (Values, error) {
	raw, err := q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return Defaults(), nil
	}
	if err != nil {
		return Values{}, err
	}
	v := Defaults()
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return Values{}, fmt.Errorf("setting %s: %w", key, err)
	}

	return v, nil
}

// Save stores the settings.
func Save(ctx context.Context, q *store.Queries, v Values) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}

	return q.SetSetting(ctx, store.SetSettingParams{Key: key, Value: string(raw)})
}

// Configured reports whether the settings are complete enough to run a job:
// they are valid, a minimum of one default user is selected, and the two
// quality profiles are selected.
func (v Values) Configured() bool {
	return v.Validate() == nil && len(v.JellyfinUsers) > 0 && v.SonarrProfileID != 0 && v.RadarrProfileID != 0
}

// Validate returns what is missing or wrong, without a call to the services.
// The users and the quality profiles can be empty: their lists come from the
// services, so the connections are saved first.
func (v Values) Validate() error {
	var errs []error
	for _, f := range []struct{ name, value string }{
		{"Jellyfin URL", v.JellyfinURL}, {"Sonarr URL", v.SonarrURL}, {"Radarr URL", v.RadarrURL},
	} {
		if u, err := url.Parse(f.value); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("the %s must be an http or https URL", f.name))
		}
	}
	for _, f := range []struct{ name, value string }{
		{"Jellyfin API key", v.JellyfinKey}, {"Sonarr API key", v.SonarrKey}, {"Radarr API key", v.RadarrKey},
	} {
		if f.value == "" {
			errs = append(errs, fmt.Errorf("the %s is missing", f.name))
		}
	}
	if v.EpisodeMinGB < 0 || v.MovieMinGB < 0 {
		errs = append(errs, errors.New("a size limit cannot be negative"))
	}
	if (v.TelegramToken == "") != (v.TelegramChatID == "") {
		errs = append(errs, errors.New("the Telegram bot token and the chat ID go together: set the two, or none"))
	}
	if v.SearchTimeout <= 0 || v.RetryAfter <= 0 {
		errs = append(errs, errors.New("the search timeout and the retry time must be more than 0"))
	}

	return errors.Join(errs...)
}
