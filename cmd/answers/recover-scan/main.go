package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/answers/s3scans"
)

func main() {
	if err := run(); err != nil {
		slog.Error("scan recovery failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("usage: recover-scan <attachment-id>")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("invalid answers database configuration")
	}
	defer pool.Close()
	storage, err := s3scans.New(os.Getenv("S3_ENDPOINT"), os.Getenv("S3_BUCKET"), os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"))
	if err != nil {
		return err
	}
	removed, err := answers.NewPostgres(pool).RecoverScan(ctx, os.Args[1], storage.Delete)
	if err != nil {
		return err
	}
	if removed {
		_, err = fmt.Fprintln(os.Stdout, "scan reservation removed")
	} else {
		_, err = fmt.Fprintln(os.Stdout, "no pending reservation")
	}
	return err
}
