package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/indiependente/jellyseen/internal/store"
)

type fakeJobs struct {
	q        *store.Queries
	interval time.Duration
}

func (f *fakeJobs) Enqueue(ctx context.Context, dry bool, trigger string) (int64, error) {
	var d int64
	if dry {
		d = 1
	}

	return f.q.EnqueueJob(ctx, store.EnqueueJobParams{DryRun: d, Trigger: trigger, CreatedAt: 1})
}

func (f *fakeJobs) Interval(context.Context) (time.Duration, error) { return f.interval, nil }

func (f *fakeJobs) SetInterval(_ context.Context, d time.Duration) error {
	f.interval = d

	return nil
}

func newTestServer(t *testing.T) (http.Handler, *store.Queries, *fakeJobs) {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := store.New(conn)
	j := &fakeJobs{q: q, interval: 6 * time.Hour}

	return New(q, j), q, j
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
	for _, want := range []string{"Queue a job", "Dry run", `value="6"`, "No jobs yet"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
}

func TestQueueJob(t *testing.T) {
	h, q, _ := newTestServer(t)

	if rec := do(t, h, http.MethodPost, "/jobs", url.Values{"dry_run": {"on"}}, false); rec.Code != http.StatusForbidden {
		t.Fatalf("plain POST: code %d", rec.Code)
	}

	rec := do(t, h, http.MethodPost, "/jobs", url.Values{"dry_run": {"on"}}, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Queued dry-run job #1") {
		t.Fatalf("code %d, body %s", rec.Code, rec.Body.String())
	}
	// An unchecked box sends nothing: a real job.
	do(t, h, http.MethodPost, "/jobs", nil, true)

	jobs, _ := q.ListJobs(t.Context(), 10)
	if len(jobs) != 2 || jobs[1].DryRun != 1 || jobs[0].DryRun != 0 || jobs[0].Trigger != "manual" {
		t.Fatalf("jobs = %+v", jobs)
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
