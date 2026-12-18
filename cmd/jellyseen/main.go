// Command jellyseen replaces watched, large movies and episodes with compact
// releases through Radarr and Sonarr, and serves a small dashboard.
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
			DryRun:          cfg.DryRun,
			Timeout:         cfg.Timeout,
			Grace:           15 * time.Minute,
			RetryAfter:      cfg.RetryAfter,
		},
		log,
	)
	log.Info("starting", "addr", cfg.Addr, "dry_run", cfg.DryRun, "interval", cfg.Interval,
		"sonarr_profile", tvProfile, "radarr_profile", movieProfile)

	go schedule(ctx, runner, cfg.Interval)

	srv := &http.Server{Addr: cfg.Addr, Handler: web.New(q, runner), ReadHeaderTimeout: 10 * time.Second}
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

// schedule runs a full pass at start and then every interval. Between passes,
// a check every 15 minutes follows the searches in progress, so a series
// gets its original profile back soon after its download.
func schedule(ctx context.Context, r *compact.Runner, every time.Duration) {
	const checkEvery = 15 * time.Minute
	t := time.NewTicker(min(every, checkEvery))
	defer t.Stop()
	var last time.Time
	for {
		var err error
		if time.Since(last) >= every {
			last = time.Now()
			err = r.Run(ctx)
		} else {
			err = r.Check(ctx)
		}
		if err != nil && !errors.Is(err, compact.ErrBusy) {
			slog.Error("scheduled run", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
