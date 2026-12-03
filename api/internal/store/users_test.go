package store

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func newUserTestStore(t *testing.T) (context.Context, *Store) {
	t.Helper()
	dsn := os.Getenv("KUBESPACES_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("KUBESPACES_TEST_DB_DSN not set; skipping DB integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return ctx, New(pool)
}

func newIntegrationUser(t *testing.T, ctx context.Context, s *Store, admin bool) *User {
	t.Helper()
	subject := "integration-admin-" + rand.Text()
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.pool.Exec(cleanup, "DELETE FROM users WHERE subject = $1", subject); err != nil {
			t.Error(err)
		}
	})
	user, err := s.UpsertUser(ctx, subject, subject+"@example.com", "Initial", admin)
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func TestUpsertUserPreservesAdminDecisionIntegration(t *testing.T) {
	ctx, s := newUserTestStore(t)
	manager := newIntegrationUser(t, ctx, s, true)
	user := newIntegrationUser(t, ctx, s, true)
	subject := user.Subject
	var err error
	if !user.IsAdmin {
		t.Fatal("first provisioning did not bootstrap the admin role")
	}
	if err := s.SetUserAdmin(ctx, manager.ID, user.ID, false); err != nil {
		t.Fatal(err)
	}
	user, err = s.UpsertUser(ctx, subject, subject+"@example.com", "Returning", true)
	if err != nil {
		t.Fatal(err)
	}
	if user.IsAdmin || user.DisplayName != "Returning" {
		t.Fatalf("revocation not kept or profile not refreshed: %+v", user)
	}
	if err := s.SetUserAdmin(ctx, manager.ID, user.ID, true); err != nil {
		t.Fatal(err)
	}
	user, err = s.UpsertUser(ctx, subject, subject+"@example.com", "Returning", false)
	if err != nil {
		t.Fatal(err)
	}
	if !user.IsAdmin {
		t.Fatal("role refresh overwrote the platform admin grant")
	}
}

func TestSetUserAdminDoesNotLoseLastAdminIntegration(t *testing.T) {
	ctx, s := newUserTestStore(t)
	first := newIntegrationUser(t, ctx, s, true)
	if err := s.SetUserAdmin(ctx, first.ID, strings.ToUpper(first.ID), false); !errors.Is(err, ErrCannotRevokeOwnAdmin) {
		t.Fatalf("self-revocation using the same UUID in uppercase: %v", err)
	}

	second := newIntegrationUser(t, ctx, s, true)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, pair := range [][2]*User{{first, second}, {second, first}} {
		go func() {
			<-start
			results <- s.SetUserAdmin(ctx, pair[0].ID, pair[1].ID, false)
		}()
	}
	close(start)
	var successes, staleRejections int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			successes++
		case errors.Is(err, ErrPlatformAdminRequired):
			staleRejections++
		default:
			t.Errorf("unexpected cross-revocation result: %v", err)
		}
	}
	if successes != 1 || staleRejections != 1 {
		t.Fatalf("want 1 success and 1 stale actor rejection, got %d and %d", successes, staleRejections)
	}
	first, err := s.GetUserBySubject(ctx, first.Subject)
	if err != nil {
		t.Fatal(err)
	}
	second, err = s.GetUserBySubject(ctx, second.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if first.IsAdmin == second.IsAdmin {
		t.Fatalf("want one remaining admin, got first=%v second=%v", first.IsAdmin, second.IsAdmin)
	}
	winner, loser := first, second
	if !first.IsAdmin {
		winner, loser = second, first
	}
	if err := s.SetUserAdmin(ctx, loser.ID, loser.ID, true); !errors.Is(err, ErrPlatformAdminRequired) {
		t.Fatalf("revoked actor's attempted re-grant: %v", err)
	}
	if err := s.SetUserAdmin(ctx, winner.ID, winner.ID, false); !errors.Is(err, ErrCannotRevokeOwnAdmin) {
		t.Fatalf("remaining admin's self-revocation: %v", err)
	}
}
