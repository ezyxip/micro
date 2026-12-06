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

	"github.com/ezyxip/micro/internal/servicehttp"
)

func main() {
    if err := run(); err != nil {
        slog.Error("answers API failed", "error", err)
        os.Exit(1)
    }
}

func run() error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", servicehttp.Health)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	internal, closeDB, err := setupAnswers(ctx, mux)
	if err != nil {
		return fmt.Errorf("answers configuration: %w", err)
	}
	defer closeDB()
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute}
    listeners := []servicehttp.Listener{{Server:srv, Serve:srv.ListenAndServe}}
    if internal != nil {
        listeners = append(listeners, servicehttp.Listener{Server:internal, Serve:func() error {
            return internal.ListenAndServeTLS(os.Getenv("ANSWERS_TLS_CERT_FILE"), os.Getenv("ANSWERS_TLS_KEY_FILE"))
        }})
    }
    return servicehttp.Run(ctx, listeners...)
}
