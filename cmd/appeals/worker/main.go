package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/appeals"
	"github.com/ezyxip/micro/internal/servicehttp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("appeals worker failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("invalid worker database settings")
	}
	defer pool.Close()
	repository := appeals.NewPostgres(pool)
	if len(os.Args) > 1 {
		if len(os.Args) != 5 || os.Args[1] != "retry" {
			return errors.New("usage: worker retry <appealId> <operatorId> <reason>")
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return repository.RetryCorrection(ctx, os.Args[2], os.Args[3], strings.TrimSpace(os.Args[4]))
	}
	client, err := servicehttp.TLSClient(os.Getenv("APPEALS_TLS_CERT_FILE"), os.Getenv("APPEALS_TLS_KEY_FILE"), os.Getenv("SERVICE_CA_FILE"))
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	worker, err := appeals.NewWorker(repository, client, os.Getenv("ANSWERS_INTERNAL_URL"))
	if err != nil {
		return err
	}
	if err := worker.Run(ctx); err != nil {
		return errors.New("worker database operation failed")
	}
	return nil
}
