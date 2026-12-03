package store

import (
	"context"
	"crypto/rand"
	"errors"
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
		if _, err := pool.Exec(cleanup, "DELETE FROM users WHERE subject LIKE $1", subject+"%"); err != nil {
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
	// Another admin keeps the revocation below from hitting the last-admin guard.
	if _, err := s.UpsertUser(ctx, subject+"-other", subject+"-other@example.com", "Other", true); err != nil {
		t.Fatal(err)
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

func TestSetUserAdminKeepsLastAdminIntegration(t *testing.T) {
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
	prefix := "integration-last-admin-" + rand.Text()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, "DELETE FROM users WHERE subject LIKE $1", prefix+"%"); err != nil {
			t.Error(err)
		}
	}()
	// Start from a known state: no other admins in this database.
	if _, err := pool.Exec(ctx, "UPDATE users SET is_admin = false WHERE is_admin"); err != nil {
		t.Fatal(err)
	}
	first, err := s.UpsertUser(ctx, prefix+"-a", prefix+"-a@example.com", "A", true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.UpsertUser(ctx, prefix+"-b", prefix+"-b@example.com", "B", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserAdmin(ctx, first.ID, false); err != nil {
		t.Fatalf("revoking one of two admins: %v", err)
	}
	if err := s.SetUserAdmin(ctx, second.ID, false); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("revoking the last admin: got %v, want ErrLastAdmin", err)
	}
	// Revoking a non-admin is a no-op even when one admin remains.
	if err := s.SetUserAdmin(ctx, first.ID, false); err != nil {
		t.Fatalf("revoking a non-admin: %v", err)
	}

	// Concurrent revocations of two admins must leave exactly one.
	if err := s.SetUserAdmin(ctx, first.ID, true); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	for _, id := range []string{first.ID, second.ID} {
		go func(id string) { errs <- s.SetUserAdmin(ctx, id, false) }(id)
	}
	var lastAdmin int
	for range 2 {
		if err := <-errs; errors.Is(err, ErrLastAdmin) {
			lastAdmin++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	var admins int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE is_admin").Scan(&admins); err != nil {
		t.Fatal(err)
	}
	if lastAdmin != 1 || admins != 1 {
		t.Fatalf("concurrent revocation: %d refused, %d admins left; want 1 and 1", lastAdmin, admins)
	}
}
