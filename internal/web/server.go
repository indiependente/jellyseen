// Package web serves the jellyseen dashboard.
package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/indiependente/jellyseen/assets"
	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/jobs"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
	"github.com/indiependente/jellyseen/internal/view"
)

// Jobs is the part of jobs.Worker the dashboard uses.
type Jobs interface {
	Enqueue(ctx context.Context, dry bool, trigger string, source int64) (int64, error)
	Apply(ctx context.Context, scan int64) (int64, error)
	AppliedBy(ctx context.Context, scan int64) (int64, error)
	Interval(ctx context.Context) (time.Duration, error)
	SetInterval(ctx context.Context, d time.Duration) error
}

// Services is what the settings page and the library page read from
// Jellyfin, Sonarr and Radarr.
type Services interface {
	// Verify reports whether the three services accept the settings.
	Verify(ctx context.Context, v settings.Values) error
	Users(ctx context.Context, v settings.Values) ([]jellyfin.User, error)
	// TestTelegram sends a test message to the Telegram chat in v.
	TestTelegram(ctx context.Context, v settings.Values) error
	// Profiles returns the quality profiles of Sonarr and of Radarr.
	Profiles(ctx context.Context, v settings.Values) (tv, movies []arr.Profile, err error)
	Titles(ctx context.Context, v settings.Values) ([]compact.LibraryTitle, error)
}

type server struct {
	q    *store.Queries
	jobs Jobs
	svc  Services
}

// New returns the HTTP handler for the dashboard.
func New(q *store.Queries, jobs Jobs, svc Services) http.Handler {
	s := &server{q: q, jobs: jobs, svc: svc}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /live", s.live)
	mux.HandleFunc("POST /jobs", s.queue)
	mux.HandleFunc("POST /schedule", s.schedule)
	mux.HandleFunc("GET /jobs/{id}", s.job)
	mux.HandleFunc("GET /settings", s.settings)
	mux.HandleFunc("POST /settings", s.saveSettings)
	mux.HandleFunc("GET /library", s.library)
	mux.HandleFunc("POST /library/{kind}/{id}", s.saveTitleUsers)
	mux.HandleFunc("POST /jobs/{id}/apply", s.apply)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(assets.Static())))

	return mux
}

func (s *server) dashboard(ctx context.Context, msg string) (view.Dashboard, error) {
	stats, err := s.q.Stats(ctx)
	if err != nil {
		return view.Dashboard{}, err
	}
	items, err := s.q.ListRecentItems(ctx, 200)
	if err != nil {
		return view.Dashboard{}, err
	}
	jobs, err := s.q.ListJobs(ctx, 20)
	if err != nil {
		return view.Dashboard{}, err
	}
	every, err := s.jobs.Interval(ctx)
	if err != nil {
		return view.Dashboard{}, err
	}

	return view.Dashboard{Stats: stats, Items: items, Jobs: jobs, Interval: every, Message: msg}, nil
}

func (s *server) render(w http.ResponseWriter, r *http.Request, msg string, comp func(view.Dashboard) templ.Component) {
	d, err := s.dashboard(r.Context(), msg)
	if err != nil {
		fail(w, "load the dashboard", err)

		return
	}
	if err := comp(d).Render(r.Context(), w); err != nil {
		slog.Error("render", "err", err)
	}
}

func fail(w http.ResponseWriter, what string, err error) {
	slog.Error(what, "err", err)
	http.Error(w, "cannot "+what, http.StatusInternalServerError)
}

// page shows the dashboard, or the settings page until the settings are
// complete.
func (s *server) page(w http.ResponseWriter, r *http.Request) {
	v, err := settings.Load(r.Context(), s.q)
	if err != nil {
		fail(w, "load the settings", err)

		return
	}
	if !v.Configured() {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)

		return
	}
	s.render(w, r, "", view.Page)
}

func (s *server) live(w http.ResponseWriter, r *http.Request) { s.render(w, r, "", view.Live) }

// stats serves the totals as JSON, for dashboards such as Homepage's
// customapi widget.
func (s *server) stats(w http.ResponseWriter, r *http.Request) {
	st, err := s.q.Stats(r.Context())
	if err != nil {
		fail(w, "load the stats", err)

		return
	}
	queued, err := s.q.CountQueuedJobs(r.Context())
	if err != nil {
		fail(w, "load the stats", err)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		SavedBytes int64 `json:"saved_bytes"`
		Replaced   int64 `json:"replaced"`
		Searching  int64 `json:"searching"`
		NoRelease  int64 `json:"no_release"`
		QueuedJobs int64 `json:"queued_jobs"`
	}{st.SavedBytes, st.Done, st.Searching, st.NoRelease, queued})
}

// fromHTMX reports whether the request came from the dashboard. A browser
// sends the HX-Request header cross-origin only after a CORS preflight, which
// this server never allows, so the check stops cross-site form posts.
func fromHTMX(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("HX-Request") != "true" {
		http.Error(w, "forbidden", http.StatusForbidden)

		return false
	}

	return true
}

// queue adds a scan: a dry-run job. Searching is a second step, from the
// scan's page.
func (s *server) queue(w http.ResponseWriter, r *http.Request) {
	if !fromHTMX(w, r) {
		return
	}
	id, err := s.jobs.Enqueue(r.Context(), true, jobs.Manual, 0)
	if err != nil {
		fail(w, "queue the scan", err)

		return
	}
	s.render(w, r, fmt.Sprintf("Queued scan #%d. Open it when it finishes to search and replace what it found.", id), view.Main)
}

// apply queues the search for the files a scan found, then opens the new job.
func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	if !fromHTMX(w, r) {
		return
	}
	scan, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}
	id, err := s.jobs.Apply(r.Context(), scan)
	switch {
	case errors.Is(err, jobs.ErrApplied):
		http.Error(w, err.Error(), http.StatusConflict)

		return
	case errors.Is(err, jobs.ErrNotApplicable):
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	case err != nil:
		fail(w, "queue the search", err)

		return
	}
	w.Header().Set("HX-Redirect", "/jobs/"+strconv.FormatInt(id, 10))
}

func (s *server) schedule(w http.ResponseWriter, r *http.Request) {
	if !fromHTMX(w, r) {
		return
	}
	hours, err := strconv.ParseFloat(r.FormValue("interval_hours"), 64)
	if err != nil || hours < 0 {
		http.Error(w, "the interval must be a number of hours, 0 or more", http.StatusBadRequest)

		return
	}
	every := time.Duration(hours * float64(time.Hour))
	if err := s.jobs.SetInterval(r.Context(), every); err != nil {
		fail(w, "save the schedule", err)

		return
	}

	msg := "Schedule off: jobs run only when you queue them."
	if every > 0 {
		msg = "Saved: a real job is queued every " + view.Hours(every) + " hours."
	}
	s.render(w, r, msg, view.Main)
}

func (s *server) job(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}
	j, err := s.q.GetJob(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)

		return
	}
	if err != nil {
		fail(w, "load the job", err)

		return
	}
	items, err := s.q.ListJobItems(r.Context(), id)
	if err != nil {
		fail(w, "load the job", err)

		return
	}
	applied, err := s.jobs.AppliedBy(r.Context(), id)
	if err != nil {
		fail(w, "load the job", err)

		return
	}
	if err := view.JobPage(j, items, applied).Render(r.Context(), w); err != nil {
		slog.Error("render", "err", err)
	}
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	v, err := settings.Load(r.Context(), s.q)
	if err != nil {
		fail(w, "load the settings", err)

		return
	}
	s.renderSettings(w, r, view.SettingsPage, view.Settings{Values: v})
}

// renderSettings adds the Jellyfin users and the quality profiles to the page
// when the connections are known.
func (s *server) renderSettings(w http.ResponseWriter, r *http.Request, comp func(view.Settings) templ.Component, d view.Settings) {
	if d.Values.JellyfinURL != "" && d.Values.JellyfinKey != "" {
		users, err := s.svc.Users(r.Context(), d.Values)
		if err != nil {
			slog.Error("list the jellyfin users", "err", err)
			d.UsersError = "Jellyfin did not return its users: " + err.Error()
		}
		d.Users = users
	}
	if d.Values.SonarrURL != "" && d.Values.SonarrKey != "" && d.Values.RadarrURL != "" && d.Values.RadarrKey != "" {
		var err error
		if d.TVProfiles, d.MovieProfiles, err = s.svc.Profiles(r.Context(), d.Values); err != nil {
			slog.Error("list the quality profiles", "err", err)
			d.ProfilesError = "No list of quality profiles: " + err.Error()
		}
	}
	if err := comp(d).Render(r.Context(), w); err != nil {
		slog.Error("render", "err", err)
	}
}

// saveSettings checks the form against the services, then stores it. An empty
// key field keeps the stored key. A rejected form comes back with status 200,
// because htmx does not swap an error response.
func (s *server) saveSettings(w http.ResponseWriter, r *http.Request) {
	if !fromHTMX(w, r) {
		return
	}
	old, err := settings.Load(r.Context(), s.q)
	if err != nil {
		fail(w, "load the settings", err)

		return
	}
	v, err := parseSettings(r, old)
	if err == nil {
		err = v.Validate()
	}
	if err == nil {
		err = s.svc.Verify(r.Context(), v)
	}
	// New Telegram settings must be able to send before they are saved.
	newTelegram := v.TelegramOn() && (v.TelegramToken != old.TelegramToken || v.TelegramChatID != old.TelegramChatID)
	if err == nil && newTelegram {
		err = s.svc.TestTelegram(r.Context(), v)
	}
	if err != nil {
		s.renderSettings(w, r, view.SettingsForm, view.Settings{Values: v, Error: err.Error()})

		return
	}
	if err := settings.Save(r.Context(), s.q, v); err != nil {
		fail(w, "save the settings", err)

		return
	}
	msg := "Saved. The next job uses these settings."
	if newTelegram {
		msg += " The Telegram chat got a test message."
	}
	if !v.Configured() {
		msg = "Saved. Now select the Jellyfin users whose watched items count and the two compact quality profiles, and save again."
	}
	s.renderSettings(w, r, view.SettingsForm, view.Settings{Values: v, Message: msg})
}

func parseSettings(r *http.Request, old settings.Values) (settings.Values, error) {
	text := func(name string) string { return strings.TrimSpace(r.FormValue(name)) }
	secret := func(name, stored string) string {
		if v := text(name); v != "" {
			return v
		}

		return stored
	}
	var errs []error
	number := func(name, label string) float64 {
		n, err := strconv.ParseFloat(text(name), 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("the %s must be a number", label))
		}

		return n
	}
	// A profile comes from a list, and no selection is 0.
	profile := func(name, label string) int {
		if text(name) == "" {
			return 0
		}
		id, err := strconv.Atoi(text(name))
		if err != nil || id < 0 {
			errs = append(errs, fmt.Errorf("the %s must come from the list", label))
		}

		return id
	}
	hours := func(name, label string) time.Duration {
		return time.Duration(number(name, label) * float64(time.Hour))
	}
	v := settings.Values{
		JellyfinURL:     text("jellyfin_url"),
		JellyfinKey:     secret("jellyfin_key", old.JellyfinKey),
		JellyfinUsers:   r.Form["jellyfin_user"],
		SonarrURL:       text("sonarr_url"),
		SonarrKey:       secret("sonarr_key", old.SonarrKey),
		SonarrProfileID: profile("sonarr_profile", "Sonarr quality profile"),
		RadarrURL:       text("radarr_url"),
		RadarrKey:       secret("radarr_key", old.RadarrKey),
		RadarrProfileID: profile("radarr_profile", "Radarr quality profile"),
		EpisodeMinGB:    number("episode_min_gb", "episode size limit"),
		MovieMinGB:      number("movie_min_gb", "movie size limit"),
		SearchTimeout:   hours("search_timeout_hours", "search timeout"),
		RetryAfter:      hours("retry_after_hours", "retry time"),
		// Radarr and Sonarr keep tag labels in lowercase.
		SkipTag:        strings.ToLower(text("skip_tag")),
		TelegramChatID: text("telegram_chat"),
	}
	// An empty chat turns Telegram off, and the token goes with it.
	if v.TelegramChatID != "" {
		v.TelegramToken = secret("telegram_token", old.TelegramToken)
	}

	return v, errors.Join(errs...)
}

// library shows the movies and the series, each with its Jellyfin users.
func (s *server) library(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := settings.Load(ctx, s.q)
	if err != nil {
		fail(w, "load the settings", err)

		return
	}
	if !v.Configured() {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)

		return
	}
	users, err := s.svc.Users(ctx, v)
	if err != nil {
		fail(w, "list the Jellyfin users", err)

		return
	}
	titles, err := s.svc.Titles(ctx, v)
	if err != nil {
		fail(w, "list the movies and the series", err)

		return
	}
	own, err := settings.TitleUsers(ctx, s.q)
	if err != nil {
		fail(w, "load the users of the titles", err)

		return
	}
	if err := view.LibraryPage(view.Library{Users: users, Defaults: v.JellyfinUsers, Titles: titles, Own: own}).Render(ctx, w); err != nil {
		slog.Error("render", "err", err)
	}
}

// saveTitleUsers stores the users of one title. No user gives the title the
// default users again.
func (s *server) saveTitleUsers(w http.ResponseWriter, r *http.Request) {
	if !fromHTMX(w, r) {
		return
	}
	kind := r.PathValue("kind")
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || (kind != settings.KindMovie && kind != settings.KindSeries) {
		http.NotFound(w, r)

		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)

		return
	}
	users := r.PostForm["user"]
	if err := settings.SetTitleUsers(r.Context(), s.q, settings.Title{Kind: kind, ProviderID: id}, users); err != nil {
		fail(w, "save the users of the title", err)

		return
	}
	// The page updates the label of the dropdown by itself.
	w.WriteHeader(http.StatusNoContent)
}
