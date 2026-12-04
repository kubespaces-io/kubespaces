package config

import (
	"fmt"
	"os"
	"strconv"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	tenantDefaultCPUEnv      = "KUBESPACES_TENANT_DEFAULT_CPU"
	tenantDefaultMemoryEnv   = "KUBESPACES_TENANT_DEFAULT_MEMORY"
	tenantDefaultStorageEnv  = "KUBESPACES_TENANT_DEFAULT_STORAGE"
	tenantEnforceMaximumsEnv = "KUBESPACES_TENANT_ENFORCE_QUOTA_MAXIMUMS"
)

// TenantResourceDefaults controls opt-in defaults for API-created tenants.
type TenantResourceDefaults struct {
	CPU, Memory, Storage string
	EnforceMaximums      bool
}

func loadTenantResourceDefaults() (TenantResourceDefaults, error) {
	defaults := TenantResourceDefaults{
		CPU:     os.Getenv(tenantDefaultCPUEnv),
		Memory:  os.Getenv(tenantDefaultMemoryEnv),
		Storage: os.Getenv(tenantDefaultStorageEnv),
	}
	if raw := os.Getenv(tenantEnforceMaximumsEnv); raw != "" {
		enforce, err := strconv.ParseBool(raw)
		if err != nil {
			return TenantResourceDefaults{}, fmt.Errorf("%s must be a boolean", tenantEnforceMaximumsEnv)
		}
		defaults.EnforceMaximums = enforce
	}
	for _, spec := range []struct{ key, value string }{
		{tenantDefaultCPUEnv, defaults.CPU},
		{tenantDefaultMemoryEnv, defaults.Memory},
		{tenantDefaultStorageEnv, defaults.Storage},
	} {
		if spec.value == "" {
			if defaults.EnforceMaximums {
				return TenantResourceDefaults{}, fmt.Errorf("%s is required when %s is enabled", spec.key, tenantEnforceMaximumsEnv)
			}
			continue
		}
		q, err := resource.ParseQuantity(spec.value)
		if err != nil || q.Sign() <= 0 {
			return TenantResourceDefaults{}, fmt.Errorf("%s must be a positive Kubernetes resource quantity", spec.key)
		}
	}
	return defaults, nil
}
