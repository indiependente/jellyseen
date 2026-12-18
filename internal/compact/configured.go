package compact

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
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

// LibraryTitle is a Radarr movie or a Sonarr series, for the library page.
type LibraryTitle struct {
	settings.Title
	Name string
}

// Services reads from Jellyfin, Sonarr and Radarr for the settings page and
// the library page. It never writes.
type Services struct {
	hc *http.Client
}

// NewServices returns the Services that use hc.
func NewServices(hc *http.Client) Services { return Services{hc: hc} }

// Verify reports whether Jellyfin, Sonarr and Radarr accept the settings: the
// two quality profiles and each selected user must exist.
func (s Services) Verify(ctx context.Context, v settings.Values) error {
	if _, _, _, _, err := apps(ctx, v, s.hc); err != nil {
		return err
	}
	users, err := s.Users(ctx, v)
	if err != nil {
		return err
	}
	for _, id := range v.JellyfinUsers {
		if !slices.ContainsFunc(users, func(u jellyfin.User) bool { return u.ID == id }) {
			return fmt.Errorf("jellyfin user %q not found", id)
		}
	}

	return nil
}

// Users returns the Jellyfin users.
func (s Services) Users(ctx context.Context, v settings.Values) ([]jellyfin.User, error) {
	return jellyfin.New(v.JellyfinURL, v.JellyfinKey, s.hc).Users(ctx)
}

// Titles returns the Radarr movies and the Sonarr series, sorted by name.
func (s Services) Titles(ctx context.Context, v settings.Values) ([]LibraryTitle, error) {
	movies, err := arr.New(v.RadarrURL, v.RadarrKey, s.hc).Movies(ctx)
	if err != nil {
		return nil, fmt.Errorf("radarr: %w", err)
	}
	series, err := arr.New(v.SonarrURL, v.SonarrKey, s.hc).Series(ctx)
	if err != nil {
		return nil, fmt.Errorf("sonarr: %w", err)
	}
	titles := make([]LibraryTitle, 0, len(movies)+len(series))
	for _, m := range movies {
		titles = append(titles, LibraryTitle{Kind: settings.KindMovie, ProviderID: m.TmdbID, Name: m.Title})
	}
	for _, sr := range series {
		titles = append(titles, LibraryTitle{Kind: settings.KindSeries, ProviderID: sr.TvdbID, Name: sr.Title})
	}
	slices.SortStableFunc(titles, func(a, b LibraryTitle) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return titles, nil
}

// apps returns the Sonarr and Radarr clients with the ids of the two compact
// quality profiles.
func apps(ctx context.Context, v settings.Values, hc *http.Client) (sonarr, radarr *arr.Client, tvProfile, movieProfile int, err error) {
	sonarr = arr.New(v.SonarrURL, v.SonarrKey, hc)
	radarr = arr.New(v.RadarrURL, v.RadarrKey, hc)
	if tvProfile, err = sonarr.ProfileID(ctx, v.SonarrProfile); err != nil {
		return nil, nil, 0, 0, fmt.Errorf("sonarr: %w", err)
	}
	if movieProfile, err = radarr.ProfileID(ctx, v.RadarrProfile); err != nil {
		return nil, nil, 0, 0, fmt.Errorf("radarr: %w", err)
	}

	return sonarr, radarr, tvProfile, movieProfile, nil
}

func build(ctx context.Context, v settings.Values, q *store.Queries, hc *http.Client, log *slog.Logger) (*Runner, error) {
	if !v.Configured() {
		return nil, settings.ErrNotConfigured
	}
	sonarr, radarr, tvProfile, movieProfile, err := apps(ctx, v, hc)
	if err != nil {
		return nil, err
	}

	return New(
		jellyfin.New(v.JellyfinURL, v.JellyfinKey, hc),
		sonarr, radarr, q,
		Settings{
			Users:           v.JellyfinUsers,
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
