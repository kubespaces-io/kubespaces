package config

import "testing"

func TestLoadRateLimits(t *testing.T) {
	t.Setenv("KUBESPACES_API_READS_PER_MINUTE", "")
	t.Setenv("KUBESPACES_API_MUTATIONS_PER_MINUTE", "42")
	t.Setenv("KUBESPACES_API_TENANT_CREATES_PER_MINUTE", "0")
	t.Setenv("KUBESPACES_API_TENANT_DELETES_PER_MINUTE", "")
	t.Setenv("KUBESPACES_API_INVITATIONS_PER_HOUR", "")
	want := DefaultRateLimits()
	want.MutationsPerMinute = 42
	want.TenantCreatesPerMinute = 0

	if got, err := LoadRateLimits(); got != want || err != nil {
		t.Fatalf("LoadRateLimits() = %+v, %v; want %+v", got, err, want)
	}

	t.Setenv("KUBESPACES_API_MUTATIONS_PER_MINUTE", "-1")
	if _, err := LoadRateLimits(); err == nil {
		t.Fatal("negative limits must be rejected")
	}
}
