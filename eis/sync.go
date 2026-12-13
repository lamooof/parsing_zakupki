package eis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"zakupki-parser/config"
	"zakupki-parser/database"
)

var Moscow = time.FixedZone("MSK", 3*3600)

type Feed struct {
	Config      config.EIS
	OldestFirst bool
	Store       *database.Store
	Log         *slog.Logger
	client      *Client
	prepared    string
}

// Step claims one request or archive. Progress is committed with the records.
func (f *Feed) Step(ctx context.Context) (bool, error) {
	cfg := f.Config
	if err := cfg.TokenError(); err != nil {
		return false, err
	}
	if f.client == nil {
		f.client = New(cfg)
	}
	today := time.Now().In(Moscow).Format(time.DateOnly)
	if f.prepared != today {
		if err := f.Store.PrepareEISBatches(ctx, cfg.Regions, cfg.Types, cfg.From, today); err != nil {
			return false, err
		}
		f.prepared = today
	}
	b, err := f.Store.NextEISBatch(ctx, cfg.Regions, cfg.Types, cfg.From, today, f.OldestFirst)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = f.process(ctx, b); err != nil {
		if IsNetworkError(err) && ctx.Err() == nil {
			if retryErr := f.Store.RetryEISBatch(ctx, b); retryErr != nil {
				return false, errors.Join(err, retryErr)
			}
		}
		return false, fmt.Errorf("регион %s, документ %s, дата %s: %w", b.Region, b.Kind, b.Day, err)
	}
	return true, nil
}

func (f *Feed) process(ctx context.Context, b database.EISBatch) error {
	if b.Archive == "" {
		urls, err := f.client.Request(ctx, b.Region, b.Kind, b.Day)
		if err != nil {
			return err
		}
		return f.Store.SetEISArchives(ctx, b, urls)
	}
	data, err := f.client.Download(ctx, b.Archive)
	if err != nil {
		return err
	}
	if config.IsPlan(b.Kind) {
		err = f.Store.ImportEISPlans(ctx, b, func(emit func(database.EISPlan) error) error { return DecodePlans(data, b.Kind, emit) })
	} else {
		err = f.Store.ImportEISBatch(ctx, b, func(emit func(database.EISNotice) error) error { return DecodeArchive(data, b.Kind, b.Region, emit) })
	}
	if err == nil {
		f.Log.Info("архив ЕИС обработан", "region", b.Region, "kind", b.Kind, "day", b.Day)
	}
	return err
}
