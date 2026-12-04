package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

type adminHandlerStore struct {
	*handlerTenancyFixture
	listErr    error
	setErr     error
	listCalled bool
	setCalled  bool
	setID      string
	setActorID string
	setAdmin   bool
}

func (f *adminHandlerStore) ListUsers(context.Context) ([]store.User, error) {
	f.listCalled = true
	return []store.User{{ID: "target", Email: "target@example.com", IsAdmin: true}}, f.listErr
}

func (f *adminHandlerStore) SetUserAdmin(_ context.Context, actorID, id string, value bool) error {
	f.setCalled, f.setActorID, f.setID, f.setAdmin = true, actorID, id, value
	return f.setErr
}

func TestAdminListUsersAuthorization(t *testing.T) {
	for _, tt := range []struct {
		name      string
		anonymous bool
		admin     bool
		storeErr  error
		status    int
	}{
		{name: "unauthenticated", anonymous: true, status: http.StatusUnauthorized},
		{name: "member rejected", status: http.StatusForbidden},
		{name: "admin lists users", admin: true, status: http.StatusOK},
		{name: "store failure", admin: true, storeErr: errTestTenancyStore, status: http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &adminHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, tt.admin), listErr: tt.storeErr}
			user := &f.user
			if tt.anonymous {
				user = nil
			}
			rec := doTenancyHandlerRequest(f, user, http.MethodGet, "/admin/users", "")
			requireTenancyStatus(t, rec, tt.status)
			if f.listCalled != tt.admin {
				t.Fatalf("ListUsers called = %v, want %v", f.listCalled, tt.admin)
			}
			if tt.status == http.StatusOK {
				users := decodeTenancyResponse[[]userResponse](t, rec)
				if len(users) != 1 || users[0].ID != "target" || !users[0].IsAdmin {
					t.Fatalf("unexpected user list: %+v", users)
				}
			}
		})
	}
}

func TestAdminSetUserAdmin(t *testing.T) {
	for _, tt := range []struct {
		name       string
		admin      bool
		body       string
		storeErr   error
		callsStore bool
		status     int
	}{
		{name: "member rejected", body: `{"isAdmin":true}`, status: http.StatusForbidden},
		{name: "invalid JSON", admin: true, body: `{"isAdmin":`, status: http.StatusBadRequest},
		{name: "missing flag", admin: true, body: `{}`, status: http.StatusBadRequest},
		{name: "null flag", admin: true, body: `{"isAdmin":null}`, status: http.StatusBadRequest},
		{name: "wrong flag type", admin: true, body: `{"isAdmin":"false"}`, status: http.StatusBadRequest},
		{name: "stale admin", admin: true, body: `{"isAdmin":false}`, storeErr: store.ErrPlatformAdminRequired, callsStore: true, status: http.StatusForbidden},
		{name: "self revocation", admin: true, body: `{"isAdmin":false}`, storeErr: store.ErrCannotRevokeOwnAdmin, callsStore: true, status: http.StatusConflict},
		{name: "user missing", admin: true, body: `{"isAdmin":false}`, storeErr: store.ErrNotFound, callsStore: true, status: http.StatusNotFound},
		{name: "store failure", admin: true, body: `{"isAdmin":false}`, storeErr: errTestTenancyStore, callsStore: true, status: http.StatusInternalServerError},
		{name: "admin clears flag", admin: true, body: `{"isAdmin":false}`, callsStore: true, status: http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &adminHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, tt.admin), setErr: tt.storeErr}
			rec := doTenancyHandlerRequest(f, &f.user, http.MethodPost, "/admin/users/target/admin", tt.body)
			requireTenancyStatus(t, rec, tt.status)
			if f.setCalled != tt.callsStore || (f.setCalled && (f.setActorID != f.user.ID || f.setID != "target" || f.setAdmin)) {
				t.Fatalf("SetUserAdmin call mismatch: called=%v actor=%q id=%q admin=%v", f.setCalled, f.setActorID, f.setID, f.setAdmin)
			}
			if tt.status == http.StatusOK {
				got := decodeTenancyResponse[map[string]bool](t, rec)
				if admin, exists := got["isAdmin"]; !exists || admin {
					t.Fatalf("expected isAdmin:false, got %+v", got)
				}
			}
		})
	}
}
func TestAdminSetUserAdminGrant(t *testing.T) {
	f := &adminHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, true)}
	rec := doTenancyHandlerRequest(f, &f.user, http.MethodPost, "/admin/users/target/admin", `{"isAdmin":true}`)
	requireTenancyStatus(t, rec, http.StatusOK)
	if !f.setCalled || f.setActorID != f.user.ID || f.setID != "target" || !f.setAdmin {
		t.Fatalf("SetUserAdmin call mismatch: called=%v id=%q admin=%v", f.setCalled, f.setID, f.setAdmin)
	}
	if got := decodeTenancyResponse[map[string]bool](t, rec); !got["isAdmin"] {
		t.Fatalf("expected isAdmin:true, got %+v", got)
	}
}
