package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kubespaces-io/kubespaces/api/internal/auth"
	"github.com/kubespaces-io/kubespaces/api/internal/config"
	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

type adminTestTenancy struct {
	TenancyStore
	users map[string]store.User
}

func newAdminTestTenancy() *adminTestTenancy {
	return &adminTestTenancy{users: make(map[string]store.User)}
}

func (f *adminTestTenancy) UpsertUser(_ context.Context, subject, email, displayName string, bootstrapAdmin bool) (*store.User, error) {
	user, exists := f.users[subject]
	if !exists {
		user = store.User{ID: subject, Subject: subject, IsAdmin: bootstrapAdmin}
	}
	user.Email, user.DisplayName = email, displayName
	f.users[subject] = user
	return &user, nil
}

func (f *adminTestTenancy) SetUserAdmin(_ context.Context, actorID, id string, admin bool) error {
	if !f.users[actorID].IsAdmin {
		return store.ErrPlatformAdminRequired
	}
	if actorID == id && !admin {
		return store.ErrCannotRevokeOwnAdmin
	}
	user, exists := f.users[id]
	if !exists {
		return store.ErrNotFound
	}
	user.IsAdmin = admin
	f.users[id] = user
	return nil
}

func (f *adminTestTenancy) ListUsers(context.Context) ([]store.User, error) {
	users := make([]store.User, 0, len(f.users))
	for _, user := range f.users {
		users = append(users, user)
	}
	return users, nil
}

func TestEffectivePlatformAdminAuthorization(t *testing.T) {
	tenants, cluster := newFakeStore(), newFakeCluster()
	seedTenant(tenants, cluster, "other-tenant", "owner@example.com", "Ready")
	seedTenant(tenants, cluster, "own-tenant", "returning@example.com", "Ready")
	cluster.kubeconfigs["other-tenant"] = []byte("example kubeconfig")
	users := newAdminTestTenancy()
	manager := &auth.Claims{Subject: "manager", Roles: []string{auth.RoleAdmin}}
	withAdminRole := &auth.Claims{Subject: "returning", Email: "returning@example.com", Roles: []string{auth.RoleMember, auth.RoleAdmin}}
	withoutAdminRole := &auth.Claims{Subject: "returning", Email: "returning@example.com", Roles: []string{auth.RoleMember}}
	request := func(claims *auth.Claims, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv := New(tenants, users, cluster, fakeAuth(claims), config.TenantResourceDefaults{})
		srv.Router().ServeHTTP(w, httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s: got status %d, want %d, body %s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}
	expectMe := func(claims *auth.Claims, admin bool) {
		t.Helper()
		w := request(claims, http.MethodGet, "/me", "", http.StatusOK)
		var me meResponse
		if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(me.Roles, auth.RoleAdmin) != admin || !slices.Contains(me.Roles, auth.RoleMember) {
			t.Fatalf("effective roles %v, want admin=%v and member", me.Roles, admin)
		}
	}
	expectList := func(claims *auth.Claims, count int) {
		t.Helper()
		w := request(claims, http.MethodGet, "/tenants", "", http.StatusOK)
		if got := len(decodeTenants(t, w)); got != count {
			t.Fatalf("listed %d tenant(s), want %d", got, count)
		}
	}

	// OIDC seeds the new record, then local grants and revocations last.
	expectMe(withAdminRole, true)
	expectList(withAdminRole, 2)
	request(manager, http.MethodPost, "/admin/users/returning/admin", `{"isAdmin":false}`, http.StatusOK)
	expectMe(withAdminRole, false)
	expectList(withAdminRole, 1)
	request(withAdminRole, http.MethodGet, "/tenants/other-tenant", "", http.StatusNotFound)
	request(withAdminRole, http.MethodGet, "/tenants/other-tenant/kubeconfig", "", http.StatusNotFound)
	request(withAdminRole, http.MethodDelete, "/tenants/other-tenant", "", http.StatusNotFound)
	request(withAdminRole, http.MethodGet, "/admin/users", "", http.StatusForbidden)

	request(manager, http.MethodPost, "/admin/users/returning/admin", `{"isAdmin":true}`, http.StatusOK)
	expectMe(withoutAdminRole, true)
	expectList(withoutAdminRole, 2)
	request(withoutAdminRole, http.MethodGet, "/tenants/other-tenant", "", http.StatusOK)
	request(withoutAdminRole, http.MethodGet, "/tenants/other-tenant/kubeconfig", "", http.StatusOK)
	request(withoutAdminRole, http.MethodGet, "/admin/users", "", http.StatusOK)
}
