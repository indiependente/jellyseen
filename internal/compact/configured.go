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
	"github.com/indiependente/jellyseen/internal/notify"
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

	return build(v, c.q, c.hc, c.log)
}

// LibraryTitle is a Radarr movie or a Sonarr series, for the library page.
type LibraryTitle struct {
	settings.Title
	Name    string
	Poster  string // public URL, or "" when the title has no poster
	Skipped bool   // the title has the skip tag, so it is never replaced
}

// Services reads from Jellyfin, Sonarr and Radarr for the settings page and
// the library page. It never writes.
type Services struct {
	hc       *http.Client
	telegram notify.Telegram
}

// NewServices returns the Services that use hc and send with telegram.
func NewServices(hc *http.Client, telegram notify.Telegram) Services {
	return Services{hc: hc, telegram: telegram}
}

// TestTelegram sends a test message to the Telegram chat in the settings.
func (s Services) TestTelegram(ctx context.Context, v settings.Values) error {
	return s.telegram.Send(ctx, v.TelegramToken, v.TelegramChatID, "jellyseen: this chat now gets the result of each job.")
}

// Verify reports whether Jellyfin, Sonarr and Radarr accept the settings: the
// three must answer, and each selected quality profile and user must exist.
func (s Services) Verify(ctx context.Context, v settings.Values) error {
	tv, movies, err := s.Profiles(ctx, v)
	if err != nil {
		return err
	}
	for _, c := range []struct {
		app      string
		id       int
		profiles []arr.Profile
	}{{"sonarr", v.SonarrProfileID, tv}, {"radarr", v.RadarrProfileID, movies}} {
		if c.id != 0 && !slices.ContainsFunc(c.profiles, func(p arr.Profile) bool { return p.ID == c.id }) {
			return fmt.Errorf("%s: quality profile %d not found", c.app, c.id)
		}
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

// Profiles returns the quality profiles of Sonarr (for TV shows) and of
// Radarr (for movies).
func (s Services) Profiles(ctx context.Context, v settings.Values) (tv, movies []arr.Profile, err error) {
	if tv, err = arr.New(v.SonarrURL, v.SonarrKey, s.hc).Profiles(ctx); err != nil {
		return nil, nil, fmt.Errorf("sonarr: %w", err)
	}
	if movies, err = arr.New(v.RadarrURL, v.RadarrKey, s.hc).Profiles(ctx); err != nil {
		return nil, nil, fmt.Errorf("radarr: %w", err)
	}

	return tv, movies, nil
}

// Users returns the Jellyfin users.
func (s Services) Users(ctx context.Context, v settings.Values) ([]jellyfin.User, error) {
	return jellyfin.New(v.JellyfinURL, v.JellyfinKey, s.hc).Users(ctx)
}

// Titles returns the Radarr movies and the Sonarr series, sorted by name.
func (s Services) Titles(ctx context.Context, v settings.Values) ([]LibraryTitle, error) {
	radarr, sonarr := arr.New(v.RadarrURL, v.RadarrKey, s.hc), arr.New(v.SonarrURL, v.SonarrKey, s.hc)
	movies, err := radarr.Movies(ctx)
	if err != nil {
		return nil, fmt.Errorf("radarr: %w", err)
	}
	series, err := sonarr.Series(ctx)
	if err != nil {
		return nil, fmt.Errorf("sonarr: %w", err)
	}
	var movieSkip, tvSkip int
	if v.SkipTag != "" {
		if movieSkip, err = radarr.TagID(ctx, v.SkipTag); err != nil {
			return nil, fmt.Errorf("radarr: %w", err)
		}
		if tvSkip, err = sonarr.TagID(ctx, v.SkipTag); err != nil {
			return nil, fmt.Errorf("sonarr: %w", err)
		}
	}
	titles := make([]LibraryTitle, 0, len(movies)+len(series))
	for _, m := range movies {
		titles = append(titles, LibraryTitle{Kind: settings.KindMovie, ProviderID: m.TmdbID, Name: m.Title, Poster: string(m.Poster), Skipped: tagged(m.Tags, movieSkip)})
	}
	for _, sr := range series {
		titles = append(titles, LibraryTitle{Kind: settings.KindSeries, ProviderID: sr.TvdbID, Name: sr.Title, Poster: string(sr.Poster), Skipped: tagged(sr.Tags, tvSkip)})
	}
	slices.SortStableFunc(titles, func(a, b LibraryTitle) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return titles, nil
}

func build(v settings.Values, q *store.Queries, hc *http.Client, log *slog.Logger) (*Runner, error) {
	if !v.Configured() {
		return nil, settings.ErrNotConfigured
	}

	return New(
		jellyfin.New(v.JellyfinURL, v.JellyfinKey, hc),
		arr.New(v.SonarrURL, v.SonarrKey, hc), arr.New(v.RadarrURL, v.RadarrKey, hc), q,
		Settings{
			Users:           v.JellyfinUsers,
			TVProfileID:     v.SonarrProfileID,
			MovieProfileID:  v.RadarrProfileID,
			EpisodeMinBytes: int64(v.EpisodeMinGB * 1e9),
			MovieMinBytes:   int64(v.MovieMinGB * 1e9),
			Timeout:         v.SearchTimeout,
			Grace:           grace,
			RetryAfter:      v.RetryAfter,
			SkipTag:         v.SkipTag,
		},
		log,
	), nil
}
