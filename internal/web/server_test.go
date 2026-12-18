package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/store"
)

type fakeRunner struct {
	runs int
	err  error
}

func (f *fakeRunner) Run(context.Context) error { f.runs++; return f.err }
func (f *fakeRunner) DryRun() bool              { return true }
func (f *fakeRunner) Last() compact.Report      { return compact.Report{} }

func newTestServer(t *testing.T) (http.Handler, *fakeRunner) {
	t.Helper()
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := store.New(conn)
	err = q.UpsertItem(t.Context(), store.UpsertItemParams{
		JellyfinID: "m1", Kind: "movie", Title: "Arrival", ArrID: 3, OldFileID: 30,
		OldSize: 20e9, State: compact.StateCandidate, CreatedAt: 1, UpdatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{}

	return New(q, r), r
}

func TestDashboard(t *testing.T) {
	h, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "Arrival") || !strings.Contains(body, "Dry run") {
		t.Fatalf("code %d, body %s", rec.Code, body)
	}
}

func TestRunNeedsHTMX(t *testing.T) {
	h, r := newTestServer(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/run", nil))
	if rec.Code != http.StatusForbidden || r.runs != 0 {
		t.Fatalf("plain POST: code %d, runs %d", rec.Code, r.runs)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/run", nil)
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || r.runs != 1 || !strings.Contains(rec.Body.String(), "Run finished") {
		t.Fatalf("htmx POST: code %d, runs %d, body %s", rec.Code, r.runs, rec.Body.String())
	}
}

func TestBusyRun(t *testing.T) {
	h, r := newTestServer(t)
	r.err = compact.ErrBusy

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/run", nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "already in progress") {
		t.Fatalf("body %s", rec.Body.String())
	}
}

func TestUnknownPathIs404(t *testing.T) {
	h, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code %d", rec.Code)
	}
}
