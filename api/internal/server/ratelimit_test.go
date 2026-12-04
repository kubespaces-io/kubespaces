package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kubespaces-io/kubespaces/api/internal/auth"
	"github.com/kubespaces-io/kubespaces/api/internal/config"
)

func TestRateLimiterSubjectAndBudgetIsolation(t *testing.T) {
	l := newRateLimiter(config.RateLimits{MutationsPerMinute: 2, ReadsPerMinute: 1})
	now := time.Now()
	l.now = func() time.Time { return now }
	if got := l.retryAfter("subject-a", rateMutation); got != 0 {
		t.Errorf("first mutation: retry after %d", got)
	}
	if got := l.retryAfter("subject-a", rateMutation); got != 0 {
		t.Errorf("second mutation: retry after %d", got)
	}
	if got := l.retryAfter("subject-a", rateMutation); got != 30 {
		t.Errorf("over-budget retry after %d, want 30", got)
	}
	if got := l.retryAfter("subject-b", rateMutation); got != 0 {
		t.Errorf("different subject: retry after %d", got)
	}
	if got := l.retryAfter("subject-a", rateRead); got != 0 {
		t.Errorf("separate read budget: retry after %d", got)
	}
	if got := l.retryAfter("subject-a", rateInvitation); got != 0 {
		t.Errorf("disabled invitation budget: retry after %d", got)
	}
	now = now.Add(30 * time.Second)
	if got := l.retryAfter("subject-a", rateMutation); got != 0 {
		t.Errorf("refilled mutation: retry after %d", got)
	}
}

func TestRateLimiterBoundsAndPrunesSubjectState(t *testing.T) {
	l := newRateLimiter(config.RateLimits{ReadsPerMinute: 1})
	l.maxTracked = 1
	now := time.Now()
	l.now = func() time.Time { return now }

	if got := l.retryAfter("tracked", rateRead); got != 0 {
		t.Fatalf("tracked subject: retry after %d", got)
	}
	if got := l.retryAfter("overflow-a", rateRead); got != 0 {
		t.Fatalf("first overflow subject: retry after %d", got)
	}
	if got := l.retryAfter("overflow-b", rateRead); got != 60 {
		t.Errorf("overflow should have a shared budget: retry after %d, want 60", got)
	}
	if len(l.subjects) != 1 {
		t.Fatalf("tracked subjects = %d, want 1", len(l.subjects))
	}
	now = now.Add(rateSubjectTTL + ratePrunePeriod)
	if got := l.retryAfter("overflow-b", rateRead); got != 0 {
		t.Errorf("new subject after pruning: retry after %d", got)
	}
	if l.subjects["overflow-b"] == nil || len(l.subjects) != 1 {
		t.Fatal("idle subject was not replaced by the new subject")
	}
}

func TestRouterRateLimitsAuthenticatedReads(t *testing.T) {
	authenticate := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var subject string
			switch r.Header.Get("Authorization") {
			case "Bearer fixture-a":
				subject = "subject-a"
			case "Bearer fixture-b":
				subject = "subject-b"
			default:
				respondError(w, http.StatusUnauthorized, "test token required")
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithClaims(r.Context(), &auth.Claims{Subject: subject})))
		})
	}
	s := New(nil, newAdminTestTenancy(), nil, authenticate, config.TenantResourceDefaults{})
	limits := newRateLimiter(config.RateLimits{ReadsPerMinute: 1})
	now := time.Now()
	limits.now = func() time.Time { return now }
	router := s.router(limits)
	cases := []struct {
		path, token, ip string
		want            int
	}{
		{"/api/v1/me", "fixture-a", "192.0.2.1", http.StatusOK},
		{"/api/v1/me", "fixture-a", "192.0.2.2", http.StatusTooManyRequests},
		{"/api/v1/me", "fixture-b", "192.0.2.2", http.StatusOK},
		{"/api/v1/me", "", "192.0.2.1", http.StatusUnauthorized},
		{"/healthz", "", "192.0.2.1", http.StatusOK},
		{"/healthz", "", "192.0.2.1", http.StatusOK},
	}
	for i, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("X-Forwarded-For", tc.ip)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("case %d: status = %d, want %d", i, rec.Code, tc.want)
		}
		if tc.want == http.StatusTooManyRequests && rec.Header().Get("Retry-After") != "60" {
			t.Fatal("429 response must carry its retry delay")
		}
	}
}

func TestRouterHasSeparateTenantMutationBudgets(t *testing.T) {
	fs := newFakeStore()
	fc := newFakeCluster()
	limits := config.DefaultRateLimits()
	limits.TenantCreatesPerMinute = 1
	limits.TenantDeletesPerMinute = 1
	s := New(fs, newAdminTestTenancy(), fc, fakeAuth(memberClaims), config.TenantResourceDefaults{})
	router := s.RouterWithRateLimits(limits)
	for i, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/v1/tenants", `{"name":"test-alpha","resources":{"cpu":"2","memory":"4Gi","storage":"10Gi"}}`, http.StatusCreated},
		{http.MethodPost, "/api/v1/tenants", `{"name":"test-beta","resources":{"cpu":"2","memory":"4Gi","storage":"10Gi"}}`, http.StatusTooManyRequests},
		{http.MethodDelete, "/api/v1/tenants/test-alpha", "", http.StatusAccepted},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if rec.Code != tc.want {
			t.Fatalf("case %d: status = %d, want %d; body: %s", i, rec.Code, tc.want, rec.Body.String())
		}
	}
}
