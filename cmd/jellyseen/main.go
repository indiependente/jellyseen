// Command jellyseen replaces watched, large movies and episodes with compact
// releases through Radarr and Sonarr. It runs jobs from a queue and serves a
// small dashboard.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/indiependente/jellyseen/internal/arr"
	"github.com/indiependente/jellyseen/internal/compact"
	"github.com/indiependente/jellyseen/internal/config"
	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/jobs"
	"github.com/indiependente/jellyseen/internal/store"
	"github.com/indiependente/jellyseen/internal/web"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("exit", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	conn, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	hc := &http.Client{Timeout: 60 * time.Second}
	sonarr := arr.New(cfg.SonarrURL, cfg.SonarrKey, hc)
	radarr := arr.New(cfg.RadarrURL, cfg.RadarrKey, hc)
	tvProfile, err := sonarr.ProfileID(ctx, cfg.SonarrProfile)
	if err != nil {
		return fmt.Errorf("sonarr: %w", err)
	}
	movieProfile, err := radarr.ProfileID(ctx, cfg.RadarrProfile)
	if err != nil {
		return fmt.Errorf("radarr: %w", err)
	}

	q := store.New(conn)
	runner := compact.New(
		jellyfin.New(cfg.JellyfinURL, cfg.JellyfinKey, cfg.JellyfinUser, hc),
		sonarr, radarr, q,
		compact.Settings{
			TVProfileID:     tvProfile,
			MovieProfileID:  movieProfile,
			EpisodeMinBytes: int64(cfg.EpisodeMinGB * 1e9),
			MovieMinBytes:   int64(cfg.MovieMinGB * 1e9),
			Timeout:         cfg.Timeout,
			Grace:           15 * time.Minute,
			RetryAfter:      cfg.RetryAfter,
		},
		log,
	)
	worker := jobs.New(q, runner, log)
	if err := worker.Recover(ctx); err != nil {
		return fmt.Errorf("recover jobs: %w", err)
	}
	log.Info("starting", "addr", cfg.Addr, "sonarr_profile", tvProfile, "radarr_profile", movieProfile)

	go worker.Start(ctx)

	srv := &http.Server{Addr: cfg.Addr, Handler: web.New(q, worker), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}
