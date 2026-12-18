// Package web serves the jellyseen dashboard.
package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/a-h/templ"

	"github.com/indiependente/jellyseen/assets"
	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/store"
	"github.com/indiependente/jellyseen/internal/view"
)

// Runner is the part of compact.Runner the dashboard uses.
type Runner interface {
	Run(ctx context.Context) error
	DryRun() bool
	Last() compact.Report
}

type server struct {
	q      *store.Queries
	runner Runner
}

// New returns the HTTP handler for the dashboard.
func New(q *store.Queries, runner Runner) http.Handler {
	s := &server{q: q, runner: runner}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /panel", s.panel)
	mux.HandleFunc("POST /run", s.run)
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
	last := s.runner.Last()
	d := view.Dashboard{Stats: stats, Items: items, DryRun: s.runner.DryRun(), LastRun: last.At, Message: msg}
	if last.Err != nil {
		d.LastErr = last.Err.Error()
	}

	return d, nil
}

func (s *server) render(w http.ResponseWriter, r *http.Request, msg string, comp func(view.Dashboard) templ.Component) {
	d, err := s.dashboard(r.Context(), msg)
	if err != nil {
		slog.Error("load dashboard", "err", err)
		http.Error(w, "cannot load the dashboard", http.StatusInternalServerError)

		return
	}
	if err := comp(d).Render(r.Context(), w); err != nil {
		slog.Error("render", "err", err)
	}
}

func (s *server) page(w http.ResponseWriter, r *http.Request)  { s.render(w, r, "", view.Page) }
func (s *server) panel(w http.ResponseWriter, r *http.Request) { s.render(w, r, "", view.Panel) }

// run starts a pass and returns the refreshed panel. Only htmx can send the
// HX-Request header cross-origin after a CORS preflight, which this server
// never allows, so the header check stops cross-site form posts.
func (s *server) run(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") != "true" {
		http.Error(w, "forbidden", http.StatusForbidden)

		return
	}

	msg := "Run finished."
	err := s.runner.Run(context.WithoutCancel(r.Context()))
	switch {
	case errors.Is(err, compact.ErrBusy):
		msg = "A run is already in progress."
	case err != nil:
		msg = "Run finished with errors: " + err.Error()
	}
	s.render(w, r, msg, view.Panel)
}
