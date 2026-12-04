package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

type invitationHandlerStore struct {
	*handlerTenancyFixture
	addr     string
	getErr   error
	writeErr error
	write    string
	role     string
}

func (f *invitationHandlerStore) CreateOrgInvitation(_ context.Context, org, inviter, email, role string, expires time.Time) (*store.OrgInvitation, error) {
	f.checkCreate(org, inviter, email, role, expires)
	return &store.OrgInvitation{ID: "invite-1", OrganizationID: org, InviteeEmail: email, Role: role, Status: store.InvitePending}, f.writeErr
}

func (f *invitationHandlerStore) CreateProjectInvitation(_ context.Context, project, org, inviter, email, role string, expires time.Time) (*store.ProjectInvitation, error) {
	if project != f.project.ID {
		f.t.Fatalf("invitation project = %q, want %q", project, f.project.ID)
	}
	f.checkCreate(org, inviter, email, role, expires)
	return &store.ProjectInvitation{ID: "invite-1", ProjectID: project, OrganizationID: org, InviteeEmail: email, Role: role, Status: store.InvitePending}, f.writeErr
}

func (f *invitationHandlerStore) checkCreate(org, inviter, email, role string, expires time.Time) {
	f.t.Helper()
	if org != f.org.ID || inviter != f.user.ID || email != f.addr {
		f.t.Fatalf("invite scope: org=%q inviter=%q email=%q", org, inviter, email)
	}
	if want := time.Now().AddDate(0, 0, invitationDays); expires.Before(want.Add(-time.Minute)) || expires.After(want.Add(time.Minute)) {
		f.t.Fatalf("expiry = %v, want approximately %v", expires, want)
	}
	f.write, f.role = "create", role
}

func (f *invitationHandlerStore) GetOrgInvitation(_ context.Context, id string) (*store.OrgInvitation, error) {
	f.checkInvitationID(id)
	return &store.OrgInvitation{ID: id, OrganizationID: f.org.ID, InviteeEmail: f.addr}, f.getErr
}

func (f *invitationHandlerStore) GetProjectInvitation(_ context.Context, id string) (*store.ProjectInvitation, error) {
	f.checkInvitationID(id)
	return &store.ProjectInvitation{ID: id, ProjectID: f.project.ID, OrganizationID: f.org.ID, InviteeEmail: f.addr}, f.getErr
}

func (f *invitationHandlerStore) AcceptOrgInvitation(_ context.Context, id, user string) error {
	return f.accept(id, user)
}

func (f *invitationHandlerStore) AcceptProjectInvitation(_ context.Context, id, user string) error {
	return f.accept(id, user)
}

func (f *invitationHandlerStore) SetOrgInvitationStatus(_ context.Context, id, status string) error {
	return f.decline(id, status)
}

func (f *invitationHandlerStore) SetProjectInvitationStatus(_ context.Context, id, status string) error {
	return f.decline(id, status)
}

func (f *invitationHandlerStore) accept(id, user string) error {
	f.checkInvitationID(id)
	if user != f.user.ID {
		f.t.Fatalf("accepted with user = %q, want %q", user, f.user.ID)
	}
	f.write = "accept"
	return f.writeErr
}

func (f *invitationHandlerStore) decline(id, status string) error {
	f.checkInvitationID(id)
	if status != store.InviteDeclined {
		f.t.Fatalf("invitation status = %q, want declined", status)
	}
	f.write = "decline"
	return f.writeErr
}

func (f *invitationHandlerStore) checkInvitationID(id string) {
	f.t.Helper()
	if id != "invite-1" {
		f.t.Fatalf("invitation = %q, want invite-1", id)
	}
}

func TestCreateInvitations(t *testing.T) {
	for _, resource := range []struct {
		name, path, authorizedRole string
	}{
		{name: "organization", path: "/organizations/org-1/invitations", authorizedRole: store.RoleAdmin},
		{name: "project", path: "/projects/project-1/invitations", authorizedRole: store.RoleMaintainer},
	} {
		t.Run(resource.name, func(t *testing.T) {
			for _, tt := range []struct {
				name, body    string
				authorized    bool
				writeErr      error
				wantStoreCall bool
				status        int
			}{
				{name: "member cannot invite", body: `{"email":"invitee@example.com"}`, status: http.StatusForbidden},
				{name: "invalid JSON", body: `{"email":`, authorized: true, status: http.StatusBadRequest},
				{name: "missing email", body: `{}`, authorized: true, status: http.StatusBadRequest},
				{name: "invalid role", body: `{"email":"invitee@example.com","role":"invalid"}`, authorized: true, status: http.StatusBadRequest},
				{name: "valid invitation", body: `{"email":" invitee@example.com "}`, authorized: true, wantStoreCall: true, status: http.StatusCreated},
				{name: "store failure", body: `{"email":"invitee@example.com"}`, authorized: true, writeErr: errTestTenancyStore, wantStoreCall: true, status: http.StatusInternalServerError},
			} {
				t.Run(tt.name, func(t *testing.T) {
					f := &invitationHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, false),
						addr: "invitee@example.com", writeErr: tt.writeErr}
					f.orgRole, f.projectRole = store.RoleMember, store.RoleMember
					if tt.authorized && resource.name == "organization" {
						f.orgRole = resource.authorizedRole
					} else if tt.authorized {
						f.projectRole = resource.authorizedRole
					}
					rec := doTenancyHandlerRequest(f, &f.user, http.MethodPost, resource.path, tt.body)
					requireTenancyStatus(t, rec, tt.status)
					if (f.write == "create") != tt.wantStoreCall || (tt.wantStoreCall && f.role != store.RoleMember) {
						t.Fatalf("unexpected store call: %q, role %q", f.write, f.role)
					}
					if tt.status == http.StatusCreated {
						got := decodeTenancyResponse[invitationResponse](t, rec)
						if got.ID != "invite-1" || got.InviteeEmail != f.addr || got.Status != store.InvitePending {
							t.Fatalf("unexpected invitation: %+v", got)
						}
					}
				})
			}
		})
	}
}

func TestRespondToInvitations(t *testing.T) {
	for _, resource := range []struct {
		name, idKey, idValue string
	}{
		{name: "organizations", idKey: "organizationId", idValue: "org-1"},
		{name: "projects", idKey: "projectId", idValue: "project-1"},
	} {
		t.Run(resource.name, func(t *testing.T) {
			for _, tt := range []struct {
				name, action, addr, wantWrite, wantStatus string
				getErr, writeErr                          error
				status                                    int
			}{
				{name: "accept matching address case-insensitively", action: "accept", addr: "Caller@EXAMPLE.com", wantWrite: "accept", wantStatus: store.InviteAccepted, status: http.StatusOK},
				{name: "decline matching address", action: "decline", addr: "caller@example.com", wantWrite: "decline", wantStatus: store.InviteDeclined, status: http.StatusOK},
				{name: "cannot accept another address", action: "accept", addr: "other@example.com", status: http.StatusForbidden},
				{name: "cannot decline another address", action: "decline", addr: "other@example.com", status: http.StatusForbidden},
				{name: "invitation missing", action: "accept", getErr: store.ErrNotFound, status: http.StatusNotFound},
				{name: "expired or already handled", action: "accept", addr: "caller@example.com", wantWrite: "accept", writeErr: store.ErrInviteNotAcceptable, status: http.StatusConflict},
				{name: "store error while declining", action: "decline", addr: "caller@example.com", wantWrite: "decline", writeErr: errTestTenancyStore, status: http.StatusInternalServerError},
			} {
				t.Run(tt.name, func(t *testing.T) {
					f := &invitationHandlerStore{handlerTenancyFixture: newHandlerTenancyFixture(t, false),
						addr: tt.addr, getErr: tt.getErr, writeErr: tt.writeErr}
					path := "/" + resource.name + "/invitations/invite-1/" + tt.action
					rec := doTenancyHandlerRequest(f, &f.user, http.MethodPost, path, "")
					requireTenancyStatus(t, rec, tt.status)
					if f.write != tt.wantWrite {
						t.Fatalf("store write = %q, want %q", f.write, tt.wantWrite)
					}
					if tt.status == http.StatusOK {
						got := decodeTenancyResponse[map[string]string](t, rec)
						if got["status"] != tt.wantStatus || (tt.action == "accept" && got[resource.idKey] != resource.idValue) {
							t.Fatalf("unexpected invitation response: %+v", got)
						}
					}
				})
			}
		})
	}
}
