// Command wedding-invitation serves the animated invitation, the RSVP form and
// the couple's admin panel from a single binary backed by SQLite.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	demo := flag.Bool("demo", false, "seed an empty database with sample families and a demo login (local use only)")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := prepareDataDir(cfg.DataDir); err != nil {
		return err
	}
	store, err := openStore(filepath.Join(cfg.DataDir, "wedding.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	if *demo {
		if cfg.Production() {
			return errors.New("-demo cannot be used together with an https BASE_URL")
		}
		if err := seedDemo(context.Background(), store); err != nil {
			return fmt.Errorf("seed demo: %w", err)
		}
	}

	app, err := newServer(cfg, store)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           app.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go app.housekeeping(ctx)

	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("listening", "port", cfg.Port, "turnstile", cfg.TurnstileSecret != "", "production", cfg.Production())
	if cfg.Production() && cfg.TurnstileSecret == "" {
		slog.Warn("Turnstile is not configured: forms are protected by rate limiting only")
	}
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

// unprivilegedID is the "nonroot" user of the distroless image.
const unprivilegedID = 65532

// prepareDataDir creates the data directory and, when the process starts as
// root (Fly.io mounts volumes owned by root), hands it over and drops privileges.
func prepareDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if os.Getuid() != 0 || os.Getenv("DROP_PRIVILEGES") != "1" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "wedding.db*"))
	if err != nil {
		return err
	}
	for _, path := range append(files, dir) {
		if err := os.Lchown(path, unprivilegedID, unprivilegedID); err != nil {
			return err
		}
	}
	if err := syscall.Setgroups([]int{}); err != nil {
		return err
	}
	if err := syscall.Setgid(unprivilegedID); err != nil {
		return err
	}
	return syscall.Setuid(unprivilegedID)
}
