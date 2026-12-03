package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

type projectHandlerStore struct {
	*handlerTenancyFixture
	writeErr   error
	write      string
	name       string
	memberRole string
	quota      updateQuotasRequest
}

func (f *projectHandlerStore) CreateProject(_ context.Context, p store.Project, creator string) (*store.Project, error) {
	f.t.Helper()
	if p.OrganizationID != f.org.ID || creator != f.user.ID {
		f.t.Fatalf("unexpected project scope: org=%q creator=%q", p.OrganizationID, creator)
	}
	f.write, f.name = "create", p.Name
	f.quota = updateQuotasRequest{MaxTenants: p.MaxTenants, MaxCompute: p.MaxCompute, MaxMemoryGB: p.MaxMemoryGB}
	p.ID = f.project.ID
	return &p, f.writeErr
}

func (f *projectHandlerStore) UpdateProject(_ context.Context, id, name, _ string) error {
	f.checkProjectID(id)
	f.write, f.name = "update", name
	return f.writeErr
}

func (f *projectHandlerStore) UpdateProjectQuotas(_ context.Context, id string, tenants, cpu, memory int) error {
	f.checkProjectID(id)
	f.write = "quotas"
	f.quota = updateQuotasRequest{MaxTenants: tenants, MaxCompute: cpu, MaxMemoryGB: memory}
	return f.writeErr
}

func (f *projectHandlerStore) DeleteProject(_ context.Context, id string) error {
	f.checkProjectID(id)
	f.write = "delete"
	return f.writeErr
}

func (f *projectHandlerStore) GetUserByEmail(_ context.Context, email string) (*store.User, error) {
	if email != "invitee@example.com" {
		return nil, store.ErrNotFound
	}
	return &store.User{ID: "invitee", Email: email}, nil
}

func (f *projectHandlerStore) AddProjectMember(_ context.Context, id, userID, role string) error {
	f.checkProjectID(id)
	if userID != "invitee" {
		f.t.Fatalf("added project member %q, want invitee", userID)
	}
	f.write, f.memberRole = "add member", role
	return f.writeErr
}

func (f *projectHandlerStore) ListProjectMembers(_ context.Context, id string) ([]store.Member, error) {
	f.checkProjectID(id)
	return []store.Member{{UserID: "invitee", Email: "invitee@example.com", Role: store.RoleMember}}, nil
}

func (f *projectHandlerStore) checkProjectID(id string) {
	f.t.Helper()
	if id != f.project.ID {
		f.t.Fatalf("project = %q, want %q", id, f.project.ID)
	}
}

func TestProjectWriteRoles(t *testing.T) {
	const project = "/projects/project-1"
	const updated = `{"name":" Updated "}`
	for _, tt := range []struct {
		name, orgRole, projectRole, method, path, body string
		storeErr                                       error
		write, wantName                                string
		status                                         int
	}{
		{name: "org member creates project with defaults", orgRole: store.RoleMember, method: http.MethodPost, path: "/organizations/org-1/projects", body: updated, write: "create", wantName: "Updated", status: http.StatusCreated},
		{name: "duplicate project name", orgRole: store.RoleMember, method: http.MethodPost, path: "/organizations/org-1/projects", body: updated, write: "create", wantName: "Updated", storeErr: store.ErrConflict, status: http.StatusConflict},
		{name: "project member can read", projectRole: store.RoleMember, method: http.MethodGet, path: project, wantName: "Example project", status: http.StatusOK},
		{name: "project member cannot update", projectRole: store.RoleMember, method: http.MethodPut, path: project, body: updated, status: http.StatusForbidden},
		{name: "maintainer outside org can update", projectRole: store.RoleMaintainer, method: http.MethodPut, path: project, body: updated, write: "update", wantName: "Updated", status: http.StatusOK},
		{name: "org admin can update without project membership", orgRole: store.RoleAdmin, method: http.MethodPut, path: project, body: updated, write: "update", wantName: "Updated", status: http.StatusOK},
		{name: "malformed update", projectRole: store.RoleMaintainer, method: http.MethodPut, path: project, body: `{"name":`, status: http.StatusBadRequest},
		{name: "maintainer can delete", projectRole: store.RoleMaintainer, method: http.MethodDelete, path: project, write: "delete", status: http.StatusNoContent},
		{name: "delete store failure", projectRole: store.RoleMaintainer, method: http.MethodDelete, path: project, write: "delete", storeErr: errTestTenancyStore, status: http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &projectHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, false), writeErr: tt.storeErr}
			f.orgRole, f.projectRole = tt.orgRole, tt.projectRole
			rec := doTenancyHandlerRequest(f, &f.user, tt.method, tt.path, tt.body)
			requireTenancyStatus(t, rec, tt.status)
			if f.write != tt.write {
				t.Fatalf("store write = %q, want %q", f.write, tt.write)
			}
			if tt.write == "create" || tt.write == "update" {
				if f.name != tt.wantName {
					t.Fatalf("store name = %q, want %q", f.name, tt.wantName)
				}
			}
			if tt.orgRole == store.RoleAdmin && f.projectRoleChecks != 0 {
				t.Fatalf("org admin checked project membership %d times", f.projectRoleChecks)
			}
			if tt.status == http.StatusOK || tt.status == http.StatusCreated {
				p := decodeTenancyResponse[projectResponse](t, rec)
				if p.ID != f.project.ID || p.OrganizationID != f.org.ID || p.Name != tt.wantName {
					t.Fatalf("unexpected project response: %+v", p)
				}
				if tt.status == http.StatusCreated && (p.MaxTenants != defaultMaxTenants || p.MaxCompute != defaultMaxCompute || p.MaxMemoryGB != defaultMaxMemory) {
					t.Fatalf("created project missing default quotas: %+v", p)
				}
			}
		})
	}
}

func TestProjectQuotaChangesRequireOrganizationAdmin(t *testing.T) {
	const path = "/projects/project-1/quotas"
	for _, tt := range []struct {
		name, orgRole, projectRole string
		platformAdmin              bool
		storeErr                   error
		status                     int
	}{
		{name: "project maintainer cannot change quotas", orgRole: store.RoleMember, projectRole: store.RoleMaintainer, status: http.StatusForbidden},
		{name: "org admin can change quotas", orgRole: store.RoleAdmin, status: http.StatusOK},
		{name: "platform admin bypasses membership", platformAdmin: true, status: http.StatusOK},
		{name: "quota update store failure", orgRole: store.RoleAdmin, storeErr: errTestTenancyStore, status: http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &projectHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, tt.platformAdmin), writeErr: tt.storeErr}
			f.orgRole, f.projectRole = tt.orgRole, tt.projectRole
			rec := doTenancyHandlerRequest(f, &f.user, http.MethodPatch, path, `{"maxTenants":4,"maxMemoryGb":48}`)
			requireTenancyStatus(t, rec, tt.status)
			if (f.write == "quotas") != (tt.status != http.StatusForbidden) {
				t.Fatalf("unexpected store write: %q", f.write)
			}
			if f.projectRoleChecks != 0 {
				t.Fatalf("quota governance checked project role %d times", f.projectRoleChecks)
			}
			want := updateQuotasRequest{MaxTenants: 4, MaxCompute: f.project.MaxCompute, MaxMemoryGB: 48}
			if f.write == "quotas" && f.quota != want {
				t.Fatalf("store quotas = %+v, want %+v", f.quota, want)
			}
			if tt.status == http.StatusOK {
				p := decodeTenancyResponse[projectResponse](t, rec)
				if p.MaxTenants != want.MaxTenants || p.MaxCompute != want.MaxCompute || p.MaxMemoryGB != want.MaxMemoryGB {
					t.Fatalf("unexpected response quotas: %+v", p)
				}
			}
		})
	}
}

func TestProjectMembershipHandlers(t *testing.T) {
	const users = "/projects/project-1/users"
	f := &projectHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, false)}
	f.projectRole = store.RoleMember
	rec := doTenancyHandlerRequest(f, &f.user, http.MethodGet, users, "")
	requireTenancyStatus(t, rec, http.StatusOK)
	if got := decodeTenancyResponse[[]memberResponse](t, rec); len(got) != 1 || got[0].UserID != "invitee" {
		t.Fatalf("unexpected project members: %+v", got)
	}

	const input = `{"email":"invitee@example.com","role":"maintainer"}`
	rec = doTenancyHandlerRequest(f, &f.user, http.MethodPost, users, input)
	requireTenancyStatus(t, rec, http.StatusForbidden)
	if f.write != "" {
		t.Fatalf("member's denied request called the store: %q", f.write)
	}

	f.projectRole = store.RoleMaintainer
	rec = doTenancyHandlerRequest(f, &f.user, http.MethodPost, users, input)
	requireTenancyStatus(t, rec, http.StatusCreated)
	got := decodeTenancyResponse[memberResponse](t, rec)
	if f.write != "add member" || f.memberRole != store.RoleMaintainer || got.UserID != "invitee" || got.Role != store.RoleMaintainer {
		t.Fatalf("unexpected membership: write=%q role=%q response=%+v", f.write, f.memberRole, got)
	}
}
