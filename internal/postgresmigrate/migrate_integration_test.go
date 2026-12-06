//go:build integration

package postgresmigrate

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"os"
	"path/filepath"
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

func TestConcurrentMigrationOfExistingDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	dsn := os.Getenv("TEST_ACCESS_DSN")
	endpoint, err := url.Parse(dsn)
	if err != nil || endpoint.Host == "" {
		t.Fatal("expected a PostgreSQL fixture URL")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	schema := "migrate_" + strings.ToLower(rand.Text())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	params := endpoint.Query()
	params.Set("search_path", schema)
	endpoint.RawQuery = params.Encode()
	dir := t.TempDir()
	write := func(name, sql string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("-- +goose Up\n"+sql+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("00001_fixture.sql", "CREATE TABLE existing (value text); INSERT INTO existing VALUES ('before');")
	if err := Up(ctx, endpoint.String(), dir); err != nil {
		t.Fatal(err)
	}
	write("00002_extend.sql", "ALTER TABLE existing ADD COLUMN changed boolean NOT NULL DEFAULT true;")
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; results <- Up(ctx, endpoint.String(), dir) }()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil || second != nil {
		t.Fatalf("concurrent upgrade: %v / %v", first, second)
	}
	var value string
	var changed bool
	err = conn.QueryRow(ctx, "SELECT value,changed FROM "+schema+".existing").Scan(&value, &changed)
	if err != nil || value != "before" || !changed {
		t.Fatalf("upgraded existing row: %s %t %v", value, changed, err)
	}
}
