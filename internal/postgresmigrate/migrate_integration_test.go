//go:build integration

package postgresmigrate

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestServiceDatabaseIsolation(t *testing.T) {
	services := []string{"answers", "appeals", "access"}
	for _, service := range services {
		t.Run(service, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dsn := os.Getenv("TEST_" + strings.ToUpper(service) + "_DSN")
			if dsn == "" {
				t.Fatal("missing test database DSN")
			}
			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatal("failed to connect to isolated test database")
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := conn.Close(ctx); err != nil {
					t.Error(err)
				}
			})

			var database, role string
			var schemaExists bool
			err = conn.QueryRow(ctx, "SELECT current_database(), current_user, to_regnamespace('app') IS NOT NULL").
				Scan(&database, &role, &schemaExists)
			if err != nil || database != service || role != service || !schemaExists {
				t.Fatalf("expected migrated database owned by %s, got database=%s role=%s migrated=%t err=%v",
					service, database, role, schemaExists, err)
			}

			for _, other := range services {
				if other == service {
					continue
				}
				config := conn.Config()
				config.Database = other
				cross, err := pgx.ConnectConfig(ctx, config)
				if err == nil {
					if err := cross.Close(ctx); err != nil {
						t.Error(err)
					}
					t.Fatalf("%s connected to %s", service, other)
				}
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
					t.Fatalf("expected insufficient privilege for %s connecting to %s", service, other)
				}
			}
		})
	}
}
