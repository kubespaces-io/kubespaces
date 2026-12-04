package config

import "testing"

func TestLoadTenantResourceDefaults(t *testing.T) {
	t.Setenv(tenantDefaultCPUEnv, "")
	t.Setenv(tenantDefaultMemoryEnv, "")
	t.Setenv(tenantDefaultStorageEnv, "")

	want := TenantResourceDefaults{}
	got, err := loadTenantResourceDefaults()
	if err != nil || got != want {
		t.Fatalf("defaults = %+v, %v; want %+v", got, err, want)
	}

	t.Setenv(tenantDefaultStorageEnv, "25Gi")
	want = TenantResourceDefaults{Storage: "25Gi"}
	got, err = loadTenantResourceDefaults()
	if err != nil || got != want {
		t.Fatalf("partial defaults = %+v, %v; want %+v", got, err, want)
	}

	t.Setenv(tenantDefaultCPUEnv, "750m")
	t.Setenv(tenantDefaultMemoryEnv, "2Gi")
	t.Setenv(tenantDefaultStorageEnv, "25Gi")
	want = TenantResourceDefaults{CPU: "750m", Memory: "2Gi", Storage: "25Gi"}
	got, err = loadTenantResourceDefaults()
	if err != nil || got != want {
		t.Fatalf("configured defaults = %+v, %v; want %+v", got, err, want)
	}

	t.Setenv(tenantDefaultStorageEnv, "0")
	if _, err := loadTenantResourceDefaults(); err == nil {
		t.Fatal("expected invalid storage to be rejected")
	}
}
