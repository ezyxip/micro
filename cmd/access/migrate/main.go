package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ezyxip/micro/internal/postgresmigrate"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := postgresmigrate.Up(ctx, os.Getenv("DATABASE_URL"), "/migrations"); err != nil {
		log.Fatal(err)
	}
}
