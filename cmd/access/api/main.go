package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ezyxip/micro/internal/servicehttp"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", servicehttp.Health)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	api, closeDB, err := accessAPI(ctx)
	if err != nil {
		slog.Error("access configuration failed", "error", err)
		os.Exit(1)
	}
	defer closeDB()
	if api != nil {
		api.RegisterPublic(mux)
	}
	internal, err := internalServer(api)
	if err != nil {
		slog.Error("internal listener configuration failed", "error", err)
		os.Exit(1)
	}
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute}
	failed := make(chan error, 2)
	if internal != nil {
		go func() {
			failed <- internal.ListenAndServeTLS(os.Getenv("ACCESS_TLS_CERT_FILE"), os.Getenv("ACCESS_TLS_KEY_FILE"))
		}()
	}
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("HTTP server failed", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := srv.Shutdown(shutdown)
		if internal != nil {
			err = errors.Join(err, internal.Shutdown(shutdown))
		}
		if err != nil {
			slog.Error("HTTP shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}
