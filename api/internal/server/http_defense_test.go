package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kubespaces-io/kubespaces/api/internal/config"
)

func TestDecodeJSON(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		unknownLength bool
		want          int
	}{
		{name: "one object", body: `{"name":"sample"} `, want: http.StatusOK},
		{name: "unknown field", body: `{"extra":"sample"}`, want: http.StatusBadRequest},
		{name: "trailing value", body: `{"name":"sample"} {}`, want: http.StatusBadRequest},
		{name: "invalid value", body: `{"name":`, want: http.StatusBadRequest},
		{name: "at size limit", body: "{}" + strings.Repeat(" ", maxRequestBody-2), unknownLength: true, want: http.StatusOK},
		{name: "past size limit", body: "{}" + strings.Repeat(" ", maxRequestBody-1), unknownLength: true, want: http.StatusRequestEntityTooLarge},
		{name: "declared body too long", body: "{}" + strings.Repeat(" ", maxRequestBody-1), want: http.StatusRequestEntityTooLarge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			if tt.unknownLength {
				req.ContentLength = -1
			}
			w := httptest.NewRecorder()
			var decoded struct {
				Name string `json:"name"`
			}
			ok := decodeJSON(w, req, &decoded)
			if ok != (tt.want == http.StatusOK) || w.Code != tt.want {
				t.Fatalf("decodeJSON = %t, status = %d, want status %d", ok, w.Code, tt.want)
			}
		})
	}
}

func TestRouterSetsSecurityHeaders(t *testing.T) {
	router := New(nil, nil, nil, func(next http.Handler) http.Handler { return next }, config.TenantResourceDefaults{}).Router()
	for path, status := range map[string]int{"/healthz": http.StatusOK, "/missing": http.StatusNotFound} {
		t.Run(path, func(t *testing.T) {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != status {
				t.Fatalf("status = %d, want %d", w.Code, status)
			}
			for header, want := range map[string]string{
				"X-Content-Type-Options": "nosniff",
				"X-Frame-Options":        "DENY",
				"Cache-Control":          "no-store",
			} {
				if got := w.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}
