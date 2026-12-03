package config

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	tenantDefaultCPUEnv     = "KUBESPACES_TENANT_DEFAULT_CPU"
	tenantDefaultMemoryEnv  = "KUBESPACES_TENANT_DEFAULT_MEMORY"
	tenantDefaultStorageEnv = "KUBESPACES_TENANT_DEFAULT_STORAGE"
)

// TenantResourceDefaults covers all quotas set on API-created tenants.
type TenantResourceDefaults struct {
	CPU, Memory, Storage string
}

func loadTenantResourceDefaults() (TenantResourceDefaults, error) {
	defaults := TenantResourceDefaults{
		CPU:     envOr(tenantDefaultCPUEnv, "2"),
		Memory:  envOr(tenantDefaultMemoryEnv, "4Gi"),
		Storage: envOr(tenantDefaultStorageEnv, "10Gi"),
	}
	for _, spec := range []struct{ key, value string }{
		{tenantDefaultCPUEnv, defaults.CPU},
		{tenantDefaultMemoryEnv, defaults.Memory},
		{tenantDefaultStorageEnv, defaults.Storage},
	} {
		q, err := resource.ParseQuantity(spec.value)
		if err != nil || q.Sign() <= 0 {
			return TenantResourceDefaults{}, fmt.Errorf("%s must be a positive Kubernetes resource quantity", spec.key)
		}
	}
	return defaults, nil
}
