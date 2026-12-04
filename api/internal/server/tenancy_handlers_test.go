package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kubespaces-io/kubespaces/api/internal/auth"
	"github.com/kubespaces-io/kubespaces/api/internal/config"
	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

var errTestTenancyStore = errors.New("private storage failure")

// Embed the store interface so each handler group implements only the calls
// that it expects. Unexpected calls fail; their panic response cannot satisfy
// the JSON error assertions below.
type handlerTenancyFixture struct {
	TenancyStore
	t                 *testing.T
	user              store.User
	org               store.Organization
	project           store.Project
	orgRole           string
	projectRole       string
	orgRoleChecks     int
	projectRoleChecks int
}

func newHandlerTenancyFixture(t *testing.T, platformAdmin bool) *handlerTenancyFixture {
	return &handlerTenancyFixture{
		t:    t,
		user: store.User{ID: "caller", Subject: "caller-sub", Email: "caller@example.com", IsAdmin: platformAdmin},
		org:  store.Organization{ID: "org-1", Name: "Example org"},
		project: store.Project{ID: "project-1", OrganizationID: "org-1", Name: "Example project",
			MaxTenants: 10, MaxCompute: 12, MaxMemoryGB: 32},
	}
}

func (f *handlerTenancyFixture) UpsertUser(_ context.Context, subject, email, _ string, _ bool) (*store.User, error) {
	f.t.Helper()
	if subject != f.user.Subject || email != f.user.Email {
		f.t.Fatalf("unexpected identity: subject=%q email=%q", subject, email)
	}
	return &f.user, nil
}

func (f *handlerTenancyFixture) GetOrganization(_ context.Context, id string) (*store.Organization, error) {
	if id != f.org.ID {
		return nil, store.ErrNotFound
	}
	out := f.org
	return &out, nil
}

func (f *handlerTenancyFixture) GetOrgMemberRole(_ context.Context, id, user string) (string, error) {
	f.orgRoleChecks++
	if id != f.org.ID || user != f.user.ID || f.orgRole == "" {
		return "", store.ErrNotFound
	}
	return f.orgRole, nil
}

func (f *handlerTenancyFixture) GetProject(_ context.Context, id string) (*store.Project, error) {
	if id != f.project.ID {
		return nil, store.ErrNotFound
	}
	out := f.project
	return &out, nil
}

func (f *handlerTenancyFixture) GetProjectMemberRole(_ context.Context, id, user string) (string, error) {
	f.projectRoleChecks++
	if id != f.project.ID || user != f.user.ID || f.projectRole == "" {
		return "", store.ErrNotFound
	}
	return f.projectRole, nil
}

func doTenancyHandlerRequest(ts TenancyStore, user *store.User, method, path, body string) *httptest.ResponseRecorder {
	var authenticate Middleware = func(next http.Handler) http.Handler { return next }
	if user != nil {
		claims := &auth.Claims{Subject: user.Subject, Email: user.Email}
		if user.IsAdmin {
			claims.Roles = []string{auth.RoleAdmin}
		}
		authenticate = fakeAuth(claims)
	}
	srv := New(newFakeStore(), ts, newFakeCluster(), authenticate, config.TenantResourceDefaults{})
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	return rec
}

func requireTenancyStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, want, rec.Body)
	}
	if want >= http.StatusBadRequest {
		envelope := decodeTenancyResponse[map[string]string](t, rec)
		if envelope["error"] == "" {
			t.Fatalf("missing JSON error in %q", rec.Body.String())
		}
		if want == http.StatusInternalServerError && envelope["error"] != "internal server error" {
			t.Fatalf("unexpected client-facing storage error: %q", envelope["error"])
		}
	}
}

func decodeTenancyResponse[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var got T
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return got
}
