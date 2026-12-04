package server

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kubespaces-io/kubespaces/api/internal/auth"
	"github.com/kubespaces-io/kubespaces/api/internal/config"
	"github.com/kubespaces-io/kubespaces/api/internal/k8s"
	"github.com/kubespaces-io/kubespaces/api/internal/store"
)

var (
	testTenantDefaults = config.TenantResourceDefaults{CPU: "3", Memory: "6Gi", Storage: "15Gi"}
	adminClaims        = &auth.Claims{
		Subject: "admin-sub",
		Email:   "admin@example.com",
		Roles:   []string{auth.RoleAdmin},
	}
	memberClaims = &auth.Claims{
		Subject: "member-sub",
		Email:   "member@example.com",
		Roles:   []string{auth.RoleMember},
	}
)

func seedTenant(fs *fakeStore, fc *fakeCluster, name, owner, phase string) {
	fs.tenants[name] = store.TenantRecord{
		Name:      name,
		Owner:     owner,
		Spec:      json.RawMessage(`{"resources":{"cpu":"4"}}`),
		CreatedAt: time.Date(2026, 7, 18, 0, 0, 0, 0, time.UTC),
	}
	fc.states[name] = k8s.TenantState{Phase: phase}
}

func doRequest(t *testing.T, claims *auth.Claims, fs *fakeStore, fc *fakeCluster, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	srv := New(fs, newAdminTestTenancy(), fc, fakeAuth(claims), config.TenantResourceDefaults{})
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	return rec
}

func decodeTenants(t *testing.T, rec *httptest.ResponseRecorder) []TenantResponse {
	t.Helper()
	var tenants []TenantResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &tenants); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return tenants
}

func TestListTenants(t *testing.T) {
	tests := []struct {
		name      string
		claims    *auth.Claims
		wantNames map[string]bool
	}{
		{
			name:      "admin sees all tenants",
			claims:    adminClaims,
			wantNames: map[string]bool{"alpha": true, "beta": true},
		},
		{
			name:      "member sees only own tenants",
			claims:    memberClaims,
			wantNames: map[string]bool{"beta": true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			fs, fc := newFakeStore(), newFakeCluster()
			seedTenant(fs, fc, "alpha", "someone-else@example.com", "Ready")
			seedTenant(fs, fc, "beta", "member@example.com", "Provisioning")

			// Act
			rec := doRequest(t, tt.claims, fs, fc, http.MethodGet, "/api/v1/tenants", "")

			// Assert
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body.String())
			}
			tenants := decodeTenants(t, rec)
			if len(tenants) != len(tt.wantNames) {
				t.Fatalf("got %d tenants, want %d: %+v", len(tenants), len(tt.wantNames), tenants)
			}
			for _, tenant := range tenants {
				if !tt.wantNames[tenant.Name] {
					t.Errorf("unexpected tenant %q in response", tenant.Name)
				}
			}
		})
	}
}

func TestListTenantsPhaseFromCluster(t *testing.T) {
	// Arrange: record exists in DB but CR is gone.
	fs, fc := newFakeStore(), newFakeCluster()
	seedTenant(fs, fc, "alpha", "member@example.com", "Ready")
	seedTenant(fs, fc, "beta", "member@example.com", "Ready")
	delete(fc.states, "beta")

	// Act
	rec := doRequest(t, memberClaims, fs, fc, http.MethodGet, "/api/v1/tenants", "")

	// Assert
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	phases := map[string]string{}
	for _, tenant := range decodeTenants(t, rec) {
		phases[tenant.Name] = tenant.Phase
	}
	if phases["alpha"] != "Ready" {
		t.Errorf("alpha phase = %q, want Ready", phases["alpha"])
	}
	if phases["beta"] != k8s.PhaseUnknown {
		t.Errorf("beta phase = %q, want %q (CR missing)", phases["beta"], k8s.PhaseUnknown)
	}
}

func TestCreateTenant(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		arrange    func(fs *fakeStore, fc *fakeCluster)
		wantStatus int
	}{
		{
			name:       "valid create",
			body:       `{"name":"team-a","displayName":"Team A","resources":{"cpu":"4","memory":"8Gi"}}`,
			wantStatus: http.StatusCreated,
		},
		{
			name:       "invalid name uppercase",
			body:       `{"name":"Team-A"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "name too long",
			body:       `{"name":"` + strings.Repeat("a", 41) + `"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed json",
			body:       `{"name":`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "duplicate name conflicts",
			body: `{"name":"team-a"}`,
			arrange: func(fs *fakeStore, fc *fakeCluster) {
				seedTenant(fs, fc, "team-a", "member@example.com", "Ready")
			},
			wantStatus: http.StatusConflict,
		},
		{
			name: "cluster failure rolls back and reports 500",
			body: `{"name":"team-a"}`,
			arrange: func(_ *fakeStore, fc *fakeCluster) {
				fc.createErr = errors.New("apiserver down")
			},
			wantStatus: http.StatusInternalServerError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			fs, fc := newFakeStore(), newFakeCluster()
			if tt.arrange != nil {
				tt.arrange(fs, fc)
			}

			// Act
			rec := doRequest(t, memberClaims, fs, fc, http.MethodPost, "/api/v1/tenants", tt.body)

			// Assert
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestCreateTenantPersistsOwnerAndAudits(t *testing.T) {
	// Arrange
	fs, fc := newFakeStore(), newFakeCluster()

	// Act
	rec := doRequest(t, memberClaims, fs, fc, http.MethodPost, "/api/v1/tenants",
		`{"name":"team-a","displayName":"Team A","resources":{"cpu":"4"}}`)

	// Assert
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rec.Code, rec.Body.String())
	}
	var resp TenantResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Owner != "member@example.com" {
		t.Errorf("owner = %q, want member email", resp.Owner)
	}
	if resp.Phase != "Pending" {
		t.Errorf("phase = %q, want Pending", resp.Phase)
	}
	if resp.Resources.CPU != "4" {
		t.Errorf("resources.cpu = %q, want 4", resp.Resources.CPU)
	}
	record, ok := fs.tenants["team-a"]
	if !ok {
		t.Fatal("tenant record not persisted")
	}
	if record.Owner != "member@example.com" {
		t.Errorf("persisted owner = %q, want member email", record.Owner)
	}
	if _, ok := fc.states["team-a"]; !ok {
		t.Error("tenant CR not created")
	}
	if len(fs.auditEntries) != 1 || fs.auditEntries[0] != "tenant.create" {
		t.Errorf("audit entries = %v, want [tenant.create]", fs.auditEntries)
	}
}

func TestCreateTenantRollsBackRecordOnClusterFailure(t *testing.T) {
	// Arrange
	fs, fc := newFakeStore(), newFakeCluster()
	fc.createErr = errors.New("apiserver down")

	// Act
	rec := doRequest(t, memberClaims, fs, fc, http.MethodPost, "/api/v1/tenants", `{"name":"team-a"}`)

	// Assert
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if _, exists := fs.tenants["team-a"]; exists {
		t.Error("tenant record should have been rolled back")
	}
}

func TestGetTenantOwnership(t *testing.T) {
	tests := []struct {
		name       string
		claims     *auth.Claims
		tenant     string
		wantStatus int
	}{
		{name: "owner reads own tenant", claims: memberClaims, tenant: "mine", wantStatus: http.StatusOK},
		{name: "member cannot read others", claims: memberClaims, tenant: "theirs", wantStatus: http.StatusNotFound},
		{name: "admin reads any tenant", claims: adminClaims, tenant: "theirs", wantStatus: http.StatusOK},
		{name: "unknown tenant is 404", claims: adminClaims, tenant: "nope", wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			fs, fc := newFakeStore(), newFakeCluster()
			seedTenant(fs, fc, "mine", "member@example.com", "Ready")
			seedTenant(fs, fc, "theirs", "other@example.com", "Ready")

			// Act
			rec := doRequest(t, tt.claims, fs, fc, http.MethodGet, "/api/v1/tenants/"+tt.tenant, "")

			// Assert
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestDeleteTenant(t *testing.T) {
	// Arrange
	fs, fc := newFakeStore(), newFakeCluster()
	seedTenant(fs, fc, "mine", "member@example.com", "Ready")

	// Act
	rec := doRequest(t, memberClaims, fs, fc, http.MethodDelete, "/api/v1/tenants/mine", "")

	// Assert
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body %s", rec.Code, rec.Body.String())
	}
	if _, exists := fc.states["mine"]; exists {
		t.Error("tenant CR should have been deleted")
	}
	if _, exists := fs.tenants["mine"]; exists {
		t.Error("tenant record should have been soft-deleted")
	}
	if len(fs.auditEntries) != 1 || fs.auditEntries[0] != "tenant.delete" {
		t.Errorf("audit entries = %v, want [tenant.delete]", fs.auditEntries)
	}
}

func TestKubeconfig(t *testing.T) {
	tests := []struct {
		name       string
		arrange    func(fs *fakeStore, fc *fakeCluster)
		wantStatus int
		wantBody   string
	}{
		{
			name: "ready kubeconfig is served as yaml",
			arrange: func(fs *fakeStore, fc *fakeCluster) {
				seedTenant(fs, fc, "mine", "member@example.com", "Ready")
				fc.kubeconfigs["mine"] = []byte("apiVersion: v1\nkind: Config\n")
			},
			wantStatus: http.StatusOK,
			wantBody:   "apiVersion: v1\nkind: Config\n",
		},
		{
			name: "not ready is 409",
			arrange: func(fs *fakeStore, fc *fakeCluster) {
				seedTenant(fs, fc, "mine", "member@example.com", "Provisioning")
			},
			wantStatus: http.StatusConflict,
		},
		{
			name: "missing CR is 404",
			arrange: func(fs *fakeStore, fc *fakeCluster) {
				seedTenant(fs, fc, "mine", "member@example.com", "Ready")
				delete(fc.states, "mine")
			},
			wantStatus: http.StatusNotFound,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			fs, fc := newFakeStore(), newFakeCluster()
			tt.arrange(fs, fc)

			// Act
			rec := doRequest(t, memberClaims, fs, fc, http.MethodGet, "/api/v1/tenants/mine/kubeconfig", "")

			// Assert
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if tt.wantBody == "" {
				return
			}
			if got := rec.Body.String(); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/yaml" {
				t.Errorf("content-type = %q, want text/yaml", ct)
			}
		})
	}
}

func TestHealthzNoAuth(t *testing.T) {
	// Arrange: auth middleware that always rejects, healthz must bypass it.
	reject := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
	}
	srv := New(newFakeStore(), nil, newFakeCluster(), reject, config.TenantResourceDefaults{})

	// Act
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)

	// Assert
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}
}

func TestCreateTenantResourceDefaults(t *testing.T) {
	tests := []struct {
		name      string
		resources string
		defaults  config.TenantResourceDefaults
		want      TenantResources
	}{
		{"no defaults omitted", "", config.TenantResourceDefaults{}, TenantResources{}},
		{"no defaults null", `,"resources":null`, config.TenantResourceDefaults{}, TenantResources{}},
		{"no defaults empty", `,"resources":{}`, config.TenantResourceDefaults{}, TenantResources{}},
		{"no defaults explicit", `,"resources":{"storage":"20Gi"}`, config.TenantResourceDefaults{}, TenantResources{Storage: "20Gi"}},
		{"storage default only", "", config.TenantResourceDefaults{Storage: "15Gi"}, TenantResources{Storage: "15Gi"}},
		{"omitted", "", testTenantDefaults, TenantResources{CPU: "3", Memory: "6Gi", Storage: "15Gi"}},
		{"null", `,"resources":null`, testTenantDefaults, TenantResources{CPU: "3", Memory: "6Gi", Storage: "15Gi"}},
		{"empty object", `,"resources":{}`, testTenantDefaults, TenantResources{CPU: "3", Memory: "6Gi", Storage: "15Gi"}},
		{"partial", `,"resources":{"cpu":"500m","storage":""}`, testTenantDefaults, TenantResources{CPU: "500m", Memory: "6Gi", Storage: "15Gi"}},
		{"explicit", `,"resources":{"cpu":"4","memory":"8Gi","storage":"20Gi"}`, testTenantDefaults, TenantResources{CPU: "4", Memory: "8Gi", Storage: "20Gi"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs, fc := newFakeStore(), newFakeCluster()
			srv := New(fs, newAdminTestTenancy(), fc, fakeAuth(memberClaims), tt.defaults)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(`{"name":"team-defaults"`+tt.resources+`}`))
			rec := httptest.NewRecorder()
			srv.Router().ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated {
				t.Fatalf("status = %d, want 201; body %s", rec.Code, rec.Body.String())
			}
			var resp TenantResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Resources != tt.want {
				t.Errorf("response resources = %+v, want %+v", resp.Resources, tt.want)
			}
			record, ok := fs.tenants["team-defaults"]
			if !ok {
				t.Fatal("tenant record not persisted")
			}
			if got := resourcesFromSpec(&record); got != tt.want {
				t.Errorf("stored resources = %+v, want %+v", got, tt.want)
			}
			if fc.createdSpec == nil {
				t.Fatal("tenant CR was not created")
			}
			cr := fc.createdSpec.Resources
			wantCR := map[string]string{}
			setIfNotEmpty(wantCR, "cpu", tt.want.CPU)
			setIfNotEmpty(wantCR, "memory", tt.want.Memory)
			setIfNotEmpty(wantCR, "storage", tt.want.Storage)
			if !maps.Equal(cr, wantCR) {
				t.Errorf("CR resources = %+v, want %+v", cr, tt.want)
			}
		})
	}
}

func TestCreateTenantRejectsInvalidResourceBeforeWriting(t *testing.T) {
	for _, resource := range []string{`"cpu":"0"`, `"memory":"invalid"`, `"storage":"-1Gi"`} {
		t.Run(resource, func(t *testing.T) {
			fs, fc := newFakeStore(), newFakeCluster()
			rec := doRequest(t, memberClaims, fs, fc, http.MethodPost, "/api/v1/tenants",
				`{"name":"team-defaults","resources":{`+resource+`}}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
			}
			if len(fs.tenants) != 0 || fc.createdSpec != nil {
				t.Fatal("invalid tenant was written")
			}
		})
	}
}

func TestCreateTenantEnforcesConfiguredResourceMaximums(t *testing.T) {
	for _, tt := range []struct {
		name, fields string
		enforce      bool
		wantCode     int
		want         TenantResources
		errorField   string
	}{
		{"omitted", "", true, http.StatusCreated, TenantResources{CPU: "3", Memory: "8Gi", Storage: "20Gi"}, ""},
		{"empty falls back", `,"resources":{"memory":""}`, true, http.StatusCreated, TenantResources{CPU: "3", Memory: "8Gi", Storage: "20Gi"}, ""},
		{"equivalent units", `,"resources":{"cpu":"3000m","memory":"8192Mi","storage":"20480Mi"}`, true, http.StatusCreated, TenantResources{CPU: "3000m", Memory: "8192Mi", Storage: "20480Mi"}, ""},
		{"below ceiling", `,"resources":{"cpu":"2"}`, true, http.StatusCreated, TenantResources{CPU: "2", Memory: "8Gi", Storage: "20Gi"}, ""},
		{"cpu over", `,"resources":{"cpu":"3001m"}`, true, http.StatusBadRequest, TenantResources{}, "cpu"},
		{"memory over", `,"resources":{"memory":"8193Mi"}`, true, http.StatusBadRequest, TenantResources{}, "memory"},
		{"storage over", `,"resources":{"storage":"20481Mi"}`, true, http.StatusBadRequest, TenantResources{}, "storage"},
		{"opt-out permits higher", `,"resources":{"cpu":"4"}`, false, http.StatusCreated, TenantResources{CPU: "4", Memory: "8Gi", Storage: "20Gi"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fs, fc := newFakeStore(), newFakeCluster()
			defaults := config.TenantResourceDefaults{CPU: "3", Memory: "8Gi", Storage: "20Gi", EnforceMaximums: tt.enforce}
			router := New(fs, newAdminTestTenancy(), fc, fakeAuth(memberClaims), defaults).Router()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(`{"name":"team-defaults"`+tt.fields+`}`))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantCode, rec.Body.String())
			}
			if tt.errorField != "" {
				if !strings.Contains(rec.Body.String(), "resources."+tt.errorField+" exceeds") {
					t.Errorf("unexpected response: %s", rec.Body.String())
				}
				if len(fs.tenants) != 0 || fc.createdSpec != nil {
					t.Fatal("over-limit tenant was written")
				}
				return
			}
			var resp TenantResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Resources != tt.want {
				t.Errorf("resources = %+v, want %+v", resp.Resources, tt.want)
			}
		})
	}
}

func TestCreateTenantRejectsHostOnlyVClusterSettings(t *testing.T) {
	fields := []string{
		`"version":"0.35.2"`,
		`"kubernetesVersion":"v1.36.0"`,
		`"valuesOverrides":{"replicaCount":1}`,
	}
	callers := map[string]*auth.Claims{
		"realm admin": adminClaims,
		"member":      memberClaims,
		"no role":     {Subject: "oidc-user"},
	}
	for role, claims := range callers {
		for _, field := range fields {
			t.Run(role+"/"+field, func(t *testing.T) {
				fs, fc := newFakeStore(), newFakeCluster()
				rec := doRequest(t, claims, fs, fc, http.MethodPost, "/api/v1/tenants",
					`{"name":"team-a","vcluster":{`+field+`}}`)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403; body %s", rec.Code, rec.Body.String())
				}
				if len(fs.tenants) != 0 || len(fc.states) != 0 || len(fs.auditEntries) != 0 {
					t.Fatal("forbidden request wrote tenant state")
				}
			})
		}
	}
}

func TestCreateTenantAllowsEmptyVClusterBlock(t *testing.T) {
	for _, block := range []string{`null`, `{}`, `{"valuesOverrides":{}}`} {
		t.Run(block, func(t *testing.T) {
			fs, fc := newFakeStore(), newFakeCluster()
			rec := doRequest(t, memberClaims, fs, fc, http.MethodPost, "/api/v1/tenants",
				`{"name":"team-a","vcluster":`+block+`}`)
			if rec.Code != http.StatusCreated {
				t.Fatalf("status = %d, want 201; body %s", rec.Code, rec.Body.String())
			}
			spec := fs.tenants["team-a"].Spec
			if len(spec) == 0 || strings.Contains(string(spec), "vcluster") {
				t.Fatalf("unexpected stored spec: %s", spec)
			}
		})
	}
}
