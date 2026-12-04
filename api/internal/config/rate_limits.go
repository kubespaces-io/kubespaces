package config

import (
	"fmt"
	"os"
	"strconv"
)

// RateLimits controls per-subject budgets. Zero disables that budget.
type RateLimits struct {
	ReadsPerMinute         int
	MutationsPerMinute     int
	TenantCreatesPerMinute int
	TenantDeletesPerMinute int
	InvitationsPerHour     int
}

func DefaultRateLimits() RateLimits {
	return RateLimits{
		ReadsPerMinute:         300,
		MutationsPerMinute:     60,
		TenantCreatesPerMinute: 3,
		TenantDeletesPerMinute: 3,
		InvitationsPerHour:     20,
	}
}

// LoadRateLimits reads the optional per-subject budgets.
func LoadRateLimits() (RateLimits, error) {
	limits := DefaultRateLimits()
	settings := []struct {
		key   string
		value *int
	}{
		{"KUBESPACES_API_READS_PER_MINUTE", &limits.ReadsPerMinute},
		{"KUBESPACES_API_MUTATIONS_PER_MINUTE", &limits.MutationsPerMinute},
		{"KUBESPACES_API_TENANT_CREATES_PER_MINUTE", &limits.TenantCreatesPerMinute},
		{"KUBESPACES_API_TENANT_DELETES_PER_MINUTE", &limits.TenantDeletesPerMinute},
		{"KUBESPACES_API_INVITATIONS_PER_HOUR", &limits.InvitationsPerHour},
	}
	for _, setting := range settings {
		if raw := os.Getenv(setting.key); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > 1_000_000 {
				return RateLimits{}, fmt.Errorf("%s must be an integer from 0 to 1000000", setting.key)
			}
			*setting.value = n
		}
	}
	return limits, nil
}
