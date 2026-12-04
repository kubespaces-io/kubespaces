package config

import "testing"

func TestLoadTenantResourceDefaults(t *testing.T) {
	t.Setenv(tenantEnforceMaximumsEnv, "")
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

func TestLoadTenantQuotaMaximumEnforcement(t *testing.T) {
	t.Setenv(tenantEnforceMaximumsEnv, "true")
	t.Setenv(tenantDefaultCPUEnv, "3")
	t.Setenv(tenantDefaultMemoryEnv, "8Gi")
	t.Setenv(tenantDefaultStorageEnv, "20Gi")
	want := TenantResourceDefaults{CPU: "3", Memory: "8Gi", Storage: "20Gi", EnforceMaximums: true}
	if got, err := loadTenantResourceDefaults(); err != nil || got != want {
		t.Fatalf("defaults = %+v, %v; want %+v", got, err, want)
	}
	for _, key := range []string{tenantDefaultCPUEnv, tenantDefaultMemoryEnv, tenantDefaultStorageEnv} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := loadTenantResourceDefaults(); err == nil {
				t.Fatal("expected an unset required quota to be rejected")
			}
		})
	}
	t.Setenv(tenantEnforceMaximumsEnv, "not-a-boolean")
	if _, err := loadTenantResourceDefaults(); err == nil {
		t.Fatal("expected an invalid maximum enforcement setting to be rejected")
	}
}
