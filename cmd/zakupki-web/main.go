package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"zakupki-parser/auth"
	"zakupki-parser/config"
	"zakupki-parser/database"
	appweb "zakupki-parser/web"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func run() error {
	cfg, e := config.Load()
	if e != nil {
		return e
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	store, e := database.Open(cfg.Parser.DatabaseURL)
	if e != nil {
		return e
	}
	defer store.Close()
	for i := 0; i < 30; i++ {
		if e = store.Ping(ctx); e == nil {
			break
		}
		log.Info("ожидание PostgreSQL")
		time.Sleep(2 * time.Second)
	}
	if e != nil {
		return e
	}
	if e = store.Init(ctx); e != nil {
		return e
	}
	if cfg.Auth.Enabled {
		hash, err := auth.HashPassword(cfg.Auth.BootstrapPassword)
		if err != nil {
			return err
		}
		if err = store.EnsureUser(ctx, cfg.Auth.BootstrapEmail, hash); err != nil {
			return fmt.Errorf("create bootstrap user: %w", err)
		}
	}
	srv := &http.Server{Addr: cfg.Parser.HTTPAddr, Handler: appweb.New(ctx, cfg, store, log).Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		stop, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = srv.Shutdown(stop)
	}()
	log.Info("веб-интерфейс запущен", "address", cfg.Parser.HTTPAddr)
	e = srv.ListenAndServe()
	if e == http.ErrServerClosed {
		return nil
	}
	return e
}
