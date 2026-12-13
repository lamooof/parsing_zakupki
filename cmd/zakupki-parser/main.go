package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"zakupki-parser/config"
	"zakupki-parser/database"
	"zakupki-parser/eis"
	"zakupki-parser/parser"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pages := flag.Int("pages", cfg.Parser.MaxPages, "лимит по 10 извещений")
	query := flag.String("query", cfg.Search.SearchString, "фраза для поиска в индексе ЕИС")
	db := flag.String("database-url", cfg.Parser.DatabaseURL, "PostgreSQL connection URL")
	sync := flag.Bool("sync", false, "загрузить доступные архивы перед поиском")
	flag.Parse()
	if err = cfg.EIS.TokenError(); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	store, err := database.Open(*db)
	if err != nil {
		return err
	}
	defer store.Close()
	if err = store.Init(ctx); err != nil {
		return err
	}
	parser.ConfigureEISPool(&cfg, slog.Default())
	c := cfg.EIS
	if !*sync {
		_, err = eis.New(c).Request(ctx, c.Regions[0], c.Types[0], time.Now().In(eis.Moscow).Format(time.DateOnly))
		if err != nil {
			return err
		}
	}
	if *sync {
		feed := eis.Feed{Config: c, Store: store, Log: slog.Default()}
		for {
			ok, err := feed.Step(ctx)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	today := time.Now().In(eis.Moscow).Format(time.DateOnly)
	kinds := c.Kinds(false)
	if *query == "" {
		kinds = c.Types
	}
	have, total, err := store.EISCoverage(ctx, c.Regions, kinds, c.From, today)
	if err != nil {
		return err
	}
	if *query != "" {
		rows, err := store.SearchEIS(ctx, c.Regions, kinds, []string{"af", "ca", "pc", "pa"}, *query, c.From, today, max(1, *pages)*10)
		if err != nil {
			return err
		}
		for _, row := range rows {
			t, _, err := store.SaveEISMatch(ctx, row)
			if err != nil {
				return err
			}
			if err = json.NewEncoder(os.Stdout).Encode(t); err != nil {
				return err
			}
		}
	}
	if have == 0 || have < total {
		return fmt.Errorf("неполная выгрузка ЕИС: %d из %d. Для загрузки используйте -sync", have, total)
	}
	return nil
}
