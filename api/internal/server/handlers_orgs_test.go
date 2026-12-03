package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

type orgHandlerStore struct {
	*handlerTenancyFixture
	writeErr   error
	write      string
	name       string
	memberRole string
}

func (f *orgHandlerStore) CreateOrganization(_ context.Context, name, description, owner string) (*store.Organization, error) {
	f.t.Helper()
	if owner != f.user.ID {
		f.t.Fatalf("owner = %q, want %q", owner, f.user.ID)
	}
	f.write, f.name = "create", name
	return &store.Organization{ID: f.org.ID, Name: name, Description: description}, f.writeErr
}

func (f *orgHandlerStore) ListOrganizationsForUser(_ context.Context, id string) ([]store.OrganizationWithRole, error) {
	f.t.Helper()
	if id != f.user.ID {
		f.t.Fatalf("listed organizations for %q, want %q", id, f.user.ID)
	}
	return []store.OrganizationWithRole{{Organization: f.org, Role: store.RoleMember, IsDefault: true}}, nil
}

func (f *orgHandlerStore) UpdateOrganization(_ context.Context, id, name, _ string) error {
	f.checkOrgID(id)
	f.write, f.name = "update", name
	return f.writeErr
}

func (f *orgHandlerStore) DeleteOrganization(_ context.Context, id string) error {
	f.checkOrgID(id)
	f.write = "delete"
	return f.writeErr
}

func (f *orgHandlerStore) GetUserByEmail(_ context.Context, email string) (*store.User, error) {
	if email != "invitee@example.com" {
		return nil, store.ErrNotFound
	}
	return &store.User{ID: "invitee", Email: email}, nil
}

func (f *orgHandlerStore) AddOrgMember(_ context.Context, id, userID, role string) error {
	f.checkOrgID(id)
	f.checkMemberID(userID)
	f.write, f.memberRole = "add member", role
	return f.writeErr
}

func (f *orgHandlerStore) RemoveOrgMember(_ context.Context, id, userID string) error {
	f.checkOrgID(id)
	f.checkMemberID(userID)
	f.write = "remove member"
	return f.writeErr
}

func (f *orgHandlerStore) UpdateOrgMemberRole(_ context.Context, id, userID, role string) error {
	f.checkOrgID(id)
	f.checkMemberID(userID)
	f.write, f.memberRole = "update member", role
	return f.writeErr
}

func (f *orgHandlerStore) checkOrgID(id string) {
	f.t.Helper()
	if id != f.org.ID {
		f.t.Fatalf("organization = %q, want %q", id, f.org.ID)
	}
}

func (f *orgHandlerStore) checkMemberID(id string) {
	f.t.Helper()
	if id != "invitee" {
		f.t.Fatalf("member = %q, want invitee", id)
	}
}

func TestOrganizationReads(t *testing.T) {
	f := &orgHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, false)}
	f.orgRole = store.RoleMember
	rec := doTenancyHandlerRequest(f, &f.user, http.MethodGet, "/organizations", "")
	requireTenancyStatus(t, rec, http.StatusOK)
	orgs := decodeTenancyResponse[[]organizationResponse](t, rec)
	if len(orgs) != 1 || orgs[0].ID != f.org.ID || orgs[0].Role != store.RoleMember || !orgs[0].IsDefault {
		t.Fatalf("unexpected organization list: %+v", orgs)
	}

	rec = doTenancyHandlerRequest(f, &f.user, http.MethodGet, "/organizations/org-1", "")
	requireTenancyStatus(t, rec, http.StatusOK)
	if got := decodeTenancyResponse[organizationResponse](t, rec); got.ID != f.org.ID || got.Name != f.org.Name {
		t.Fatalf("unexpected organization: %+v", got)
	}

	rec = doTenancyHandlerRequest(f, &f.user, http.MethodGet, "/organizations/missing", "")
	requireTenancyStatus(t, rec, http.StatusNotFound)
}

func TestOrganizationWrites(t *testing.T) {
	const orgPath = "/organizations/org-1"
	const orgBody = `{"name":"  Updated  ","description":"Description"}`
	for _, tt := range []struct {
		name, role, method, path, body string
		platformAdmin                  bool
		storeErr                       error
		wantWrite, wantName, wantRole  string
		status                         int
	}{
		{name: "create owner", method: http.MethodPost, path: "/organizations", body: orgBody, wantWrite: "create", wantName: "Updated", wantRole: store.RoleOwner, status: http.StatusCreated},
		{name: "create malformed JSON", method: http.MethodPost, path: "/organizations", body: `{"name":`, status: http.StatusBadRequest},
		{name: "member cannot update", role: store.RoleMember, method: http.MethodPut, path: orgPath, body: orgBody, status: http.StatusForbidden},
		{name: "org admin updates", role: store.RoleAdmin, method: http.MethodPut, path: orgPath, body: orgBody, wantWrite: "update", wantName: "Updated", status: http.StatusOK},
		{name: "update store failure", role: store.RoleAdmin, method: http.MethodPut, path: orgPath, body: orgBody, storeErr: errTestTenancyStore, wantWrite: "update", wantName: "Updated", status: http.StatusInternalServerError},
		{name: "org admin cannot delete", role: store.RoleAdmin, method: http.MethodDelete, path: orgPath, status: http.StatusForbidden},
		{name: "owner deletes", role: store.RoleOwner, method: http.MethodDelete, path: orgPath, wantWrite: "delete", status: http.StatusNoContent},
		{name: "platform admin bypasses org role lookup", platformAdmin: true, method: http.MethodDelete, path: orgPath, wantWrite: "delete", status: http.StatusNoContent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &orgHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, tt.platformAdmin), writeErr: tt.storeErr}
			f.orgRole = tt.role
			rec := doTenancyHandlerRequest(f, &f.user, tt.method, tt.path, tt.body)
			requireTenancyStatus(t, rec, tt.status)
			if f.write != tt.wantWrite || f.name != tt.wantName {
				t.Fatalf("store write = %q %q, want %q %q", f.write, f.name, tt.wantWrite, tt.wantName)
			}
			if tt.platformAdmin && f.orgRoleChecks != 0 {
				t.Fatalf("platform admin prompted %d org role lookups", f.orgRoleChecks)
			}
			if tt.status == http.StatusOK || tt.status == http.StatusCreated {
				org := decodeTenancyResponse[organizationResponse](t, rec)
				if org.ID != f.org.ID || org.Name != tt.wantName || org.Role != tt.wantRole {
					t.Fatalf("unexpected organization response: %+v", org)
				}
			}
		})
	}
}

func TestOrganizationMembershipWrites(t *testing.T) {
	const users = "/organizations/org-1/users"
	for _, tt := range []struct {
		name, method, path, body, write, role string
		storeErr                              error
		status                                int
	}{
		{name: "new member defaults to member", method: http.MethodPost, path: users, body: `{"email":" invitee@example.com "}`, write: "add member", role: store.RoleMember, status: http.StatusCreated},
		{name: "unknown email", method: http.MethodPost, path: users, body: `{"email":"missing@example.com"}`, status: http.StatusNotFound},
		{name: "invalid role", method: http.MethodPatch, path: users + "/invitee/role", body: `{"role":"invalid"}`, status: http.StatusBadRequest},
		{name: "role change", method: http.MethodPatch, path: users + "/invitee/role", body: `{"role":"admin"}`, write: "update member", role: store.RoleAdmin, status: http.StatusOK},
		{name: "member removed", method: http.MethodDelete, path: users + "/invitee", write: "remove member", status: http.StatusNoContent},
		{name: "member already absent", method: http.MethodDelete, path: users + "/invitee", write: "remove member", storeErr: store.ErrNotFound, status: http.StatusNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &orgHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, false), writeErr: tt.storeErr}
			f.orgRole = store.RoleAdmin
			rec := doTenancyHandlerRequest(f, &f.user, tt.method, tt.path, tt.body)
			requireTenancyStatus(t, rec, tt.status)
			if f.write != tt.write || f.memberRole != tt.role {
				t.Fatalf("store write = %q (role %q), want %q (role %q)", f.write, f.memberRole, tt.write, tt.role)
			}
		})
	}
}
