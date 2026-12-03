package store

import (
	"context"
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestUpsertUserPreservesAdminDecisionIntegration(t *testing.T) {
	dsn := os.Getenv("KUBESPACES_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("KUBESPACES_TEST_DB_DSN not set; skipping DB integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := New(pool)
	subject := "integration-admin-" + rand.Text()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, "DELETE FROM users WHERE subject = $1", subject); err != nil {
			t.Error(err)
		}
	}()
	user, err := s.UpsertUser(ctx, subject, subject+"@example.com", "Initial", true)
	if err != nil {
		t.Fatal(err)
	}
	if !user.IsAdmin {
		t.Fatal("first provisioning did not bootstrap the admin role")
	}
	if err := s.SetUserAdmin(ctx, user.ID, false); err != nil {
		t.Fatal(err)
	}
	user, err = s.UpsertUser(ctx, subject, subject+"@example.com", "Returning", true)
	if err != nil {
		t.Fatal(err)
	}
	if user.IsAdmin || user.DisplayName != "Returning" {
		t.Fatalf("revocation not kept or profile not refreshed: %+v", user)
	}
	if err := s.SetUserAdmin(ctx, user.ID, true); err != nil {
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
