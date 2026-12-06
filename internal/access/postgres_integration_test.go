//go:build integration

package access

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testPostgres(t *testing.T) (*Postgres, string) {
	t.Helper()
	dsn := os.Getenv("TEST_ACCESS_DSN")
	if dsn == "" {
		t.Fatal("TEST_ACCESS_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	t.Cleanup(pool.Close)
	id := "test-" + t.Name() + "-" + rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.access_tournament WHERE id=$1", id); err != nil {
			t.Error(err)
		}
	})
	return NewPostgres(pool), id
}

func TestPostgresCommittee(t *testing.T) {
	store, id := testPostgres(t)
	ctx := t.Context()
	system := Actor{TrustedService: true}
	admin := Actor{UserID: "admin"}
	scope := Scope{TournamentID: id, TeamParticipationID: "team"}
	for _, change := range []func(*Tournament) error{
		func(v *Tournament) error { return v.AssignRole(system, "admin", TournamentAdmin) },
		func(v *Tournament) error { return v.AssignRole(admin, "operator", IntakeOperator) },
		func(v *Tournament) error { return v.ConfirmLeader(admin, "team", "leader") },
	} {
		if err := store.Update(ctx, id, change); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := store.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Authorize("operator", UploadScan, scope) || !loaded.Authorize("leader", ReadScan, scope) {
		t.Fatal("roles and leader must survive repository reads")
	}
	other, err := store.Read(ctx, id+"-other")
	if err != nil {
		t.Fatal(err)
	}
	if other.Authorize("leader", ReadScan, Scope{TournamentID: id + "-other", TeamParticipationID: "team"}) {
		t.Fatal("leadership crossed tournament boundary")
	}
	for _, change := range []func(*Tournament) error{
		func(v *Tournament) error { return v.RevokeRole(admin, "operator", IntakeOperator) },
		func(v *Tournament) error { return v.RevokeLeader(admin, "team", "leader") },
	} {
		if err := store.Update(ctx, id, change); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err = store.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Authorize("operator", UploadScan, scope) || loaded.Authorize("leader", ReadScan, scope) {
		t.Fatal("revocations must be visible in the next read")
	}
}

func TestPostgresConcurrentAdminRemoval(t *testing.T) {
	store, id := testPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	system := Actor{TrustedService: true}
	for _, idOfAdmin := range []string{"a", "b"} {
		if err := store.Update(ctx, id, func(v *Tournament) error {
			return v.AssignRole(system, idOfAdmin, TournamentAdmin)
		}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	result := make(chan error, 2)
	for _, idOfAdmin := range []string{"a", "b"} {
		go func() {
			<-start
			result <- store.Update(ctx, id, func(v *Tournament) error { return v.RemoveMember(Actor{UserID: idOfAdmin}, idOfAdmin) })
		}()
	}
	close(start)
	first, second := <-result, <-result
	if second == nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrLastAdministrator) {
		t.Fatalf("expected one success and one last-administrator conflict, got %v and %v", first, second)
	}
}
