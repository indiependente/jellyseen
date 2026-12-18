package compact

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

// grace is how long to wait after a search before an empty queue is trusted.
const grace = 15 * time.Minute

// Configured is a pass that reads the settings before each run, so a change on
// the settings page applies to the next job.
type Configured struct {
	q   *store.Queries
	hc  *http.Client
	log *slog.Logger
}

// NewConfigured returns a Configured pass.
func NewConfigured(q *store.Queries, hc *http.Client, log *slog.Logger) *Configured {
	return &Configured{q: q, hc: hc, log: log}
}

// Run does one pass with the current settings. It returns
// settings.ErrNotConfigured before the settings are complete.
func (c *Configured) Run(ctx context.Context, dry bool, only []string) (Result, error) {
	r, err := c.runner(ctx)
	if err != nil {
		return Result{}, err
	}

	return r.Run(ctx, dry, only)
}

// Check follows the searches in progress with the current settings. Before
// the settings are complete there is nothing to check.
func (c *Configured) Check(ctx context.Context) error {
	r, err := c.runner(ctx)
	if errors.Is(err, settings.ErrNotConfigured) {
		return nil
	}
	if err != nil {
		return err
	}

	return r.Check(ctx)
}

func (c *Configured) runner(ctx context.Context) (*Runner, error) {
	v, err := settings.Load(ctx, c.q)
	if err != nil {
		return nil, err
	}

	return build(ctx, v, c.q, c.hc, c.log)
}

// Verify reports whether Jellyfin, Sonarr and Radarr accept the settings: the
// user and the two quality profiles must exist. It only reads.
func Verify(ctx context.Context, hc *http.Client, v settings.Values) error {
	if _, err := build(ctx, v, nil, hc, nil); err != nil {
		return err
	}
	_, err := jellyfin.New(v.JellyfinURL, v.JellyfinKey, v.JellyfinUser, hc).UserID(ctx)

	return err
}

func build(ctx context.Context, v settings.Values, q *store.Queries, hc *http.Client, log *slog.Logger) (*Runner, error) {
	if !v.Configured() {
		return nil, settings.ErrNotConfigured
	}
	sonarr := arr.New(v.SonarrURL, v.SonarrKey, hc)
	radarr := arr.New(v.RadarrURL, v.RadarrKey, hc)
	tvProfile, err := sonarr.ProfileID(ctx, v.SonarrProfile)
	if err != nil {
		return nil, fmt.Errorf("sonarr: %w", err)
	}
	movieProfile, err := radarr.ProfileID(ctx, v.RadarrProfile)
	if err != nil {
		return nil, fmt.Errorf("radarr: %w", err)
	}

	return New(
		jellyfin.New(v.JellyfinURL, v.JellyfinKey, v.JellyfinUser, hc),
		sonarr, radarr, q,
		Settings{
			TVProfileID:     tvProfile,
			MovieProfileID:  movieProfile,
			EpisodeMinBytes: int64(v.EpisodeMinGB * 1e9),
			MovieMinBytes:   int64(v.MovieMinGB * 1e9),
			Timeout:         v.SearchTimeout,
			Grace:           grace,
			RetryAfter:      v.RetryAfter,
		},
		log,
	), nil
}
