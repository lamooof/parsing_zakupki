package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"zakupki-parser/config"
	"zakupki-parser/database"
	"zakupki-parser/parser"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка:", err)
		os.Exit(1)
	}
}
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("конфигурация: %w", err)
	}
	pages := flag.Int("pages", cfg.Parser.MaxPages, "количество страниц")
	query := flag.String("query", cfg.Search.SearchString, "поисковый запрос")
	databaseURL := flag.String("database-url", cfg.Parser.DatabaseURL, "PostgreSQL connection URL")
	noFull := flag.Bool("no-full", false, "не открывать полные страницы")
	noDocs := flag.Bool("no-documents", false, "не скачивать документы")
	ignoreCertErrors := flag.Bool("ignore-cert-errors", cfg.Parser.IgnoreCertificateErrors, "игнорировать ошибки TLS-сертификата в Chrome")
	flag.Parse()
	cfg.Parser.MaxPages = *pages
	cfg.Search.SearchString = *query
	cfg.Parser.DatabaseURL = *databaseURL
	if *noFull {
		cfg.Parser.ParseFullPages = false
	}
	if *noDocs {
		cfg.Parser.DownloadDocuments = false
	}
	cfg.Parser.IgnoreCertificateErrors = *ignoreCertErrors
	var outputs []io.Writer
	outputs = append(outputs, os.Stdout)
	if cfg.Parser.LogFile != "" {
		f, e := os.OpenFile(cfg.Parser.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if e != nil {
			return e
		}
		defer f.Close()
		outputs = append(outputs, f)
	}
	level := slog.LevelInfo
	switch strings.ToUpper(cfg.Parser.LogLevel) {
	case "DEBUG":
		level = slog.LevelDebug
	case "WARNING", "WARN":
		level = slog.LevelWarn
	case "ERROR":
		level = slog.LevelError
	}
	logger := slog.New(slog.NewTextHandler(io.MultiWriter(outputs...), &slog.HandlerOptions{Level: level}))
	store, err := database.Open(cfg.Parser.DatabaseURL)
	if err != nil {
		return err
	}
	defer store.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	logger.Info("запуск парсера", "query", cfg.Search.SearchString, "pages", cfg.Parser.MaxPages, "full_pages", cfg.Parser.ParseFullPages, "documents", cfg.Parser.DownloadDocuments)
	stats := parser.New(cfg, store, logger).Run(ctx)
	b, _ := json.MarshalIndent(stats, "", "  ")
	fmt.Println(string(b))
	if stats.Failed > 0 && stats.Success == 0 {
		return errors.New("парсинг не выполнил ни одной страницы")
	}
	return nil
}
