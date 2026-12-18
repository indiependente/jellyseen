package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/jobs"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

// fakeServices stands in for Jellyfin, Sonarr and Radarr. It has two users,
// two quality profiles in each app and two titles.
type fakeServices struct {
	verifyErr   error
	verified    settings.Values
	telegramErr error
	tested      []string // the chat of each Telegram test message
}

func (f *fakeServices) TestTelegram(_ context.Context, v settings.Values) error {
	f.tested = append(f.tested, v.TelegramChatID)

	return f.telegramErr
}

func (f *fakeServices) Verify(_ context.Context, v settings.Values) error {
	f.verified = v

	return f.verifyErr
}

func (f *fakeServices) Users(context.Context, settings.Values) ([]jellyfin.User, error) {
	return []jellyfin.User{{ID: "u1", Name: "anna"}, {ID: "u2", Name: "bob"}}, nil
}

func (f *fakeServices) Profiles(context.Context, settings.Values) (tv, movies []arr.Profile, err error) {
	return []arr.Profile{{ID: 4, Name: "HD-1080p"}, {ID: 10, Name: "Compact TV"}},
		[]arr.Profile{{ID: 4, Name: "Remux"}, {ID: 25, Name: "Compact Movies"}}, nil
}

func (f *fakeServices) Titles(context.Context, settings.Values) ([]compact.LibraryTitle, error) {
	return []compact.LibraryTitle{
		{Kind: settings.KindMovie, ProviderID: 329865, Name: "Arrival", Poster: "https://image.tmdb.org/t/p/w342/arrival.jpg"},
		{Kind: settings.KindSeries, ProviderID: 81189, Name: "Breaking Bad", Skipped: true},
	}, nil
}

type fakeJobs struct {
	q        *store.Queries
	interval time.Duration
}

func (f *fakeJobs) Enqueue(ctx context.Context, dry bool, trigger string, source int64) (int64, error) {
	var d int64
	if dry {
		d = 1
	}

	return f.q.EnqueueJob(ctx, store.EnqueueJobParams{DryRun: d, Trigger: trigger, SourceJobID: source, CreatedAt: 1})
}

func (f *fakeJobs) Apply(ctx context.Context, scan int64) (int64, error) {
	if id, _ := f.AppliedBy(ctx, scan); id != 0 {
		return 0, jobs.ErrApplied
	}

	return f.Enqueue(ctx, false, "manual", scan)
}

func (f *fakeJobs) AppliedBy(ctx context.Context, scan int64) (int64, error) {
	id, err := f.q.ApplyJobFor(ctx, scan)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}

	return id, err
}

func (f *fakeJobs) Interval(context.Context) (time.Duration, error) { return f.interval, nil }

func (f *fakeJobs) SetInterval(_ context.Context, d time.Duration) error {
	f.interval = d

	return nil
}

// newTestServer returns a server with complete settings.
func newTestServer(t *testing.T) (http.Handler, *store.Queries, *fakeJobs) {
	t.Helper()
	h, q, j := newBareServer(t, &fakeServices{})
	v := settings.Defaults()
	v.JellyfinURL, v.JellyfinKey, v.JellyfinUsers = "http://jellyfin:8096", "jellyfin-secret", []string{"u1"}
	v.SonarrURL, v.SonarrKey, v.SonarrProfileID = "http://sonarr:8989", "sonarr-secret", 10
	v.RadarrURL, v.RadarrKey, v.RadarrProfileID = "http://radarr:7878", "radarr-secret", 25
	if err := settings.Save(t.Context(), q, v); err != nil {
		t.Fatal(err)
	}

	return h, q, j
}

// newBareServer returns a server with no settings, as on a first launch.
func newBareServer(t *testing.T, svc *fakeServices) (http.Handler, *store.Queries, *fakeJobs) {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := store.New(conn)
	j := &fakeJobs{q: q, interval: 6 * time.Hour}

	return New(q, j, svc), q, j
}

func do(t *testing.T, h http.Handler, method, path string, form url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func TestDashboard(t *testing.T) {
	h, _, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/", nil, false)

	body := rec.Body.String()
	for _, want := range []string{"Queue a scan", `value="6"`, "No jobs yet"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
}

func TestQueueScan(t *testing.T) {
	h, q, _ := newTestServer(t)

	if rec := do(t, h, http.MethodPost, "/jobs", nil, false); rec.Code != http.StatusForbidden {
		t.Fatalf("plain POST: code %d", rec.Code)
	}

	// A queued job is always a scan, whatever the form sends.
	rec := do(t, h, http.MethodPost, "/jobs", url.Values{"dry_run": {"off"}}, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Queued scan #1") {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body.String())
	}
	jobs, _ := q.ListJobs(t.Context(), 10)
	if len(jobs) != 1 || jobs[0].DryRun != 1 || jobs[0].Trigger != "manual" {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestApplyScan(t *testing.T) {
	h, q, _ := newTestServer(t)
	ctx := t.Context()
	scan, _ := q.EnqueueJob(ctx, store.EnqueueJobParams{DryRun: 1, Trigger: "manual", CreatedAt: 1})
	if err := q.FinishJob(ctx, store.FinishJobParams{State: "done", Found: 1, FinishedAt: 2, ID: scan}); err != nil {
		t.Fatal(err)
	}
	if err := q.AddJobItem(ctx, store.AddJobItemParams{JobID: scan, JellyfinID: "m1", Kind: "movie", Title: "Arrival", OldSize: 20e9, Action: "candidate"}); err != nil {
		t.Fatal(err)
	}
	page := "/jobs/" + strconv.FormatInt(scan, 10)

	if body := do(t, h, http.MethodGet, page, nil, false).Body.String(); !strings.Contains(body, "Search and replace 1 file") {
		t.Fatalf("no apply button: %s", body)
	}
	if rec := do(t, h, http.MethodPost, page+"/apply", nil, false); rec.Code != http.StatusForbidden {
		t.Fatalf("plain POST: code %d", rec.Code)
	}

	rec := do(t, h, http.MethodPost, page+"/apply", nil, true)
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "/jobs/2" {
		t.Fatalf("code %d, redirect %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	if body := do(t, h, http.MethodGet, page, nil, false).Body.String(); !strings.Contains(body, "Applied in job") || strings.Contains(body, "Search and replace") {
		t.Fatalf("page after apply: %s", body)
	}
	if rec := do(t, h, http.MethodPost, page+"/apply", nil, true); rec.Code != http.StatusConflict {
		t.Fatalf("second apply: code %d", rec.Code)
	}
}

func TestSchedule(t *testing.T) {
	h, _, j := newTestServer(t)

	rec := do(t, h, http.MethodPost, "/schedule", url.Values{"interval_hours": {"1.5"}}, true)
	if j.interval != 90*time.Minute || !strings.Contains(rec.Body.String(), "every 1.5 hours") {
		t.Fatalf("interval %v, body %s", j.interval, rec.Body.String())
	}
	rec = do(t, h, http.MethodPost, "/schedule", url.Values{"interval_hours": {"0"}}, true)
	if j.interval != 0 || !strings.Contains(rec.Body.String(), "Schedule off") {
		t.Fatalf("interval %v, body %s", j.interval, rec.Body.String())
	}
	for _, bad := range []string{"-1", "abc"} {
		if rec := do(t, h, http.MethodPost, "/schedule", url.Values{"interval_hours": {bad}}, true); rec.Code != http.StatusBadRequest {
			t.Errorf("%q: code %d", bad, rec.Code)
		}
	}
}

func TestJobPage(t *testing.T) {
	h, q, _ := newTestServer(t)
	ctx := t.Context()
	id, _ := q.EnqueueJob(ctx, store.EnqueueJobParams{DryRun: 1, Trigger: "manual", CreatedAt: 1})
	if err := q.AddJobItem(ctx, store.AddJobItemParams{JobID: id, JellyfinID: "m1", Kind: "movie", Title: "Arrival", OldSize: 20e9, Action: "candidate"}); err != nil {
		t.Fatal(err)
	}

	rec := do(t, h, http.MethodGet, "/jobs/"+strconv.FormatInt(id, 10), nil, false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Arrival") || !strings.Contains(rec.Body.String(), "20.0 GB") {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/jobs/999", "/jobs/abc"} {
		if rec := do(t, h, http.MethodGet, path, nil, false); rec.Code != http.StatusNotFound {
			t.Errorf("%s: code %d", path, rec.Code)
		}
	}
}

func TestUnknownPathIs404(t *testing.T) {
	h, _, _ := newTestServer(t)
	if rec := do(t, h, http.MethodGet, "/nope", nil, false); rec.Code != http.StatusNotFound {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestStatsAPI(t *testing.T) {
	h, q, _ := newTestServer(t)
	ctx := t.Context()
	for _, it := range []store.UpsertItemParams{
		{JellyfinID: "a", Kind: "movie", Title: "A", ArrID: 1, OldFileID: 1, OldSize: 20e9, State: "searching", CreatedAt: 1, UpdatedAt: 1},
		{JellyfinID: "b", Kind: "movie", Title: "B", ArrID: 2, OldFileID: 2, OldSize: 10e9, State: "searching", CreatedAt: 1, UpdatedAt: 1},
	} {
		if err := q.UpsertItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.FinishItem(ctx, store.FinishItemParams{State: "done", NewSize: 4e9, UpdatedAt: 2, JellyfinID: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.EnqueueJob(ctx, store.EnqueueJobParams{DryRun: 1, Trigger: "manual", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}

	rec := do(t, h, http.MethodGet, "/api/stats", nil, false)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("code %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	want := `{"saved_bytes":6000000000,"replaced":1,"searching":1,"no_release":0,"queued_jobs":1}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func TestIcon(t *testing.T) {
	h, _, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/static/icon.svg", nil, false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "svg") {
		t.Fatalf("code %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if body := do(t, h, http.MethodGet, "/", nil, false).Body.String(); !strings.Contains(body, `rel="icon"`) {
		t.Fatal("page has no favicon link")
	}
}

func settingsForm() url.Values {
	return url.Values{
		"jellyfin_url": {"http://jf:8096"}, "jellyfin_key": {"jk"}, "jellyfin_user": {"u1", "u2"},
		"sonarr_url": {"http://sonarr:8989"}, "sonarr_key": {"sk"}, "sonarr_profile": {"10"},
		"radarr_url": {"http://radarr:7878"}, "radarr_key": {"rk"}, "radarr_profile": {"25"},
		"episode_min_gb": {"2.5"}, "movie_min_gb": {"8"},
		"search_timeout_hours": {"12"}, "retry_after_hours": {"48"}, "skip_tag": {" Keep "},
	}
}

func loadSettings(t *testing.T, q *store.Queries) settings.Values {
	t.Helper()
	v, err := settings.Load(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}

	return v
}

func TestFirstLaunchAsksForTheConnectionsThenTheUsersAndProfiles(t *testing.T) {
	h, q, _ := newBareServer(t, &fakeServices{})

	rec := do(t, h, http.MethodGet, "/", nil, false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings" {
		t.Fatalf("code %d, location %q", rec.Code, rec.Header().Get("Location"))
	}
	// With no connection there is no list of users or of profiles yet.
	body := do(t, h, http.MethodGet, "/settings", nil, false).Body.String()
	if !strings.Contains(body, `name="jellyfin_url"`) || strings.Contains(body, `name="jellyfin_user"`) || strings.Contains(body, `name="sonarr_profile"`) {
		t.Fatalf("first page: %s", body)
	}

	// Step 1: the connections. The page then lists the users and the profiles.
	form := settingsForm()
	for _, k := range []string{"jellyfin_user", "sonarr_profile", "radarr_profile"} {
		form.Del(k)
	}
	body = do(t, h, http.MethodPost, "/settings", form, true).Body.String()
	for _, want := range []string{"select the Jellyfin users", `value="u1"`, "anna", `value="u2"`, "bob", "Compact TV", "Compact Movies"} {
		if !strings.Contains(body, want) {
			t.Errorf("after step 1 the page lacks %q", want)
		}
	}
	if loadSettings(t, q).Configured() {
		t.Fatal("settings with no user and no profile must not be complete")
	}
	if rec := do(t, h, http.MethodGet, "/", nil, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("dashboard before the users are selected: code %d", rec.Code)
	}

	// The users alone are not enough.
	form.Set("jellyfin_user", "u1")
	do(t, h, http.MethodPost, "/settings", form, true)
	if rec := do(t, h, http.MethodGet, "/", nil, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("dashboard before the profiles are selected: code %d", rec.Code)
	}

	// Step 2: the users and the two profiles, one for each app.
	body = do(t, h, http.MethodPost, "/settings", settingsForm(), true).Body.String()
	if !strings.Contains(body, `value="u2" checked`) || !strings.Contains(body, `value="10" selected`) || !strings.Contains(body, `value="25" selected`) {
		t.Fatalf("after step 2: %s", body)
	}
	if rec := do(t, h, http.MethodGet, "/", nil, false); rec.Code != http.StatusOK {
		t.Fatalf("dashboard after setup: code %d", rec.Code)
	}
}

func TestSettingsPageHidesKeys(t *testing.T) {
	h, _, _ := newTestServer(t)

	body := do(t, h, http.MethodGet, "/settings", nil, false).Body.String()
	// The users are a dropdown checklist, and its label names the selection.
	if !strings.Contains(body, `value="http://sonarr:8989"`) || !strings.Contains(body, `value="u1" checked`) || !strings.Contains(body, `<span class="picker-label truncate">anna</span>`) {
		t.Fatalf("page lacks the stored URL or user: %s", body)
	}
	if strings.Contains(body, "secret") {
		t.Fatal("page shows a stored API key")
	}
}

func TestSaveSettings(t *testing.T) {
	svc := &fakeServices{}
	h, q, _ := newBareServer(t, svc)

	if rec := do(t, h, http.MethodPost, "/settings", settingsForm(), false); rec.Code != http.StatusForbidden {
		t.Fatalf("plain POST: code %d", rec.Code)
	}
	rec := do(t, h, http.MethodPost, "/settings", settingsForm(), true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Saved") {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body.String())
	}
	want := settings.Values{
		JellyfinURL: "http://jf:8096", JellyfinKey: "jk", JellyfinUsers: []string{"u1", "u2"},
		SonarrURL: "http://sonarr:8989", SonarrKey: "sk", SonarrProfileID: 10,
		RadarrURL: "http://radarr:7878", RadarrKey: "rk", RadarrProfileID: 25,
		EpisodeMinGB: 2.5, MovieMinGB: 8, SearchTimeout: 12 * time.Hour, RetryAfter: 48 * time.Hour,
		SkipTag: "keep",
	}
	if got := loadSettings(t, q); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(svc.verified, want) {
		t.Fatalf("saved %+v\nverified %+v\nwant %+v", got, svc.verified, want)
	}

	// An empty key field keeps the stored key.
	form := settingsForm()
	form.Set("sonarr_key", "")
	form.Set("movie_min_gb", "9")
	do(t, h, http.MethodPost, "/settings", form, true)
	if got := loadSettings(t, q); got.SonarrKey != "sk" || got.MovieMinGB != 9 {
		t.Fatalf("after the second save: %+v", got)
	}
}

func TestSaveSettingsRejects(t *testing.T) {
	h, q, _ := newBareServer(t, &fakeServices{verifyErr: errors.New("sonarr: quality profile \"Small\" not found")})

	bad := settingsForm()
	bad.Set("movie_min_gb", "abc")
	if rec := do(t, h, http.MethodPost, "/settings", bad, true); !strings.Contains(rec.Body.String(), "must be a number") {
		t.Fatalf("bad number: body %s", rec.Body.String())
	}
	bad = settingsForm()
	bad.Set("sonarr_profile", "Compact")
	if rec := do(t, h, http.MethodPost, "/settings", bad, true); !strings.Contains(rec.Body.String(), "Sonarr quality profile") {
		t.Fatalf("bad profile: body %s", rec.Body.String())
	}
	bad = settingsForm()
	bad.Set("radarr_url", "radarr")
	if rec := do(t, h, http.MethodPost, "/settings", bad, true); !strings.Contains(rec.Body.String(), "Radarr URL") {
		t.Fatalf("bad url: body %s", rec.Body.String())
	}

	rec := do(t, h, http.MethodPost, "/settings", settingsForm(), true)
	if !strings.Contains(rec.Body.String(), "not found") {
		t.Fatalf("failed check: body %s", rec.Body.String())
	}
	// The form keeps what the user typed, and nothing is saved.
	if !strings.Contains(rec.Body.String(), `value="http://jf:8096"`) {
		t.Fatalf("form lost the input: %s", rec.Body.String())
	}
	if got := loadSettings(t, q); !reflect.DeepEqual(got, settings.Defaults()) {
		t.Fatalf("settings were saved: %+v", got)
	}
}

func TestLibrary(t *testing.T) {
	h, q, _ := newTestServer(t)
	ctx := t.Context()
	series := settings.Title{Kind: settings.KindSeries, ProviderID: 81189}
	if err := settings.SetTitleUsers(ctx, q, series, []string{"u2"}); err != nil {
		t.Fatal(err)
	}

	body := do(t, h, http.MethodGet, "/library", nil, false).Body.String()
	for _, want := range []string{
		`data-kind="movie"`, `data-kind="series"`, // one section for each kind
		`id="search"`, `data-set-view="grid"`, `data-set-view="list"`, `src="/static/app.js"`,
		`data-name="arrival"`, `data-name="breaking bad"`,
		`src="https://image.tmdb.org/t/p/w342/arrival.jpg"`,
		`hx-post="/library/movie/329865"`,
		"Default users",                  // the movie has no users of its own
		`data-users="u2"`, ">bob</span>", // the series belongs to bob
		`<template id="user-options">`, // the checklist that each dropdown copies
		"Skipped",                      // the series has the skip tag
	} {
		if !strings.Contains(body, want) {
			t.Errorf("library lacks %q", want)
		}
	}
	// The users are in the page one time, not one time for each title.
	if n := strings.Count(body, `value="u1"`); n != 1 {
		t.Errorf("the page has the checkbox of u1 %d times, want 1", n)
	}

	movie := "/library/movie/329865"
	if rec := do(t, h, http.MethodPost, movie, url.Values{"user": {"u1", "u2"}}, false); rec.Code != http.StatusForbidden {
		t.Fatalf("plain POST: code %d", rec.Code)
	}
	rec := do(t, h, http.MethodPost, movie, url.Values{"user": {"u1", "u2"}}, true)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body.String())
	}
	own, _ := settings.TitleUsers(ctx, q)
	if got := own[settings.Title{Kind: settings.KindMovie, ProviderID: 329865}]; !slices.Equal(got, []string{"u1", "u2"}) {
		t.Fatalf("movie users = %v", got)
	}

	// No user selected: the title uses the default users again.
	if rec = do(t, h, http.MethodPost, "/library/series/81189", nil, true); rec.Code != http.StatusNoContent {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body.String())
	}
	if own, _ = settings.TitleUsers(ctx, q); len(own) != 1 {
		t.Fatalf("after the reset: %v", own)
	}

	for _, path := range []string{"/library/game/1", "/library/movie/abc"} {
		if rec := do(t, h, http.MethodPost, path, nil, true); rec.Code != http.StatusNotFound {
			t.Errorf("%s: code %d", path, rec.Code)
		}
	}
}

func TestLibraryBeforeSetupOpensSettings(t *testing.T) {
	h, _, _ := newBareServer(t, &fakeServices{})
	if rec := do(t, h, http.MethodGet, "/library", nil, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestTelegramSettings(t *testing.T) {
	svc := &fakeServices{}
	h, q, _ := newBareServer(t, svc)
	form := settingsForm()
	form.Set("telegram_token", "bot-secret")
	form.Set("telegram_chat", "-100")

	// The first save sends a test message.
	body := do(t, h, http.MethodPost, "/settings", form, true).Body.String()
	if got := loadSettings(t, q); got.TelegramToken != "bot-secret" || got.TelegramChatID != "-100" {
		t.Fatalf("saved %+v", got)
	}
	if !slices.Equal(svc.tested, []string{"-100"}) || !strings.Contains(body, "test message") {
		t.Fatalf("tested %v, body %s", svc.tested, body)
	}
	if strings.Contains(body, "bot-secret") {
		t.Fatal("page shows the stored bot token")
	}

	// An empty token field keeps the token, and no change sends no message.
	form.Set("telegram_token", "")
	do(t, h, http.MethodPost, "/settings", form, true)
	if got := loadSettings(t, q); got.TelegramToken != "bot-secret" || len(svc.tested) != 1 {
		t.Fatalf("saved %+v, tested %v", got, svc.tested)
	}

	// A new chat that Telegram refuses is not saved.
	svc.telegramErr = errors.New("telegram: Bad Request: chat not found")
	form.Set("telegram_chat", "-200")
	body = do(t, h, http.MethodPost, "/settings", form, true).Body.String()
	if got := loadSettings(t, q); got.TelegramChatID != "-100" || !strings.Contains(body, "chat not found") {
		t.Fatalf("saved %+v, body %s", got, body)
	}

	// An empty chat turns Telegram off and removes the token.
	svc.telegramErr = nil
	form.Set("telegram_chat", "")
	do(t, h, http.MethodPost, "/settings", form, true)
	if got := loadSettings(t, q); got.TelegramOn() || got.TelegramToken != "" || len(svc.tested) != 2 {
		t.Fatalf("saved %+v, tested %v", got, svc.tested)
	}
}
