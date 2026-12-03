package server

import (
	"net/http"

	"github.com/kubespaces-io/kubespaces/api/internal/auth"
)

// meResponse is the GET /me payload.
type meResponse struct {
	Subject string   `json:"subject"`
	Email   string   `json:"email"`
	Roles   []string `json:"roles"`
}

func handleMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "missing authentication")
		return
	}
	user, ok := caller(w, r)
	if !ok {
		return
	}
	// Preserve the existing roles response shape, but report the effective
	// platform-admin role rather than the stale token claim.
	roles := make([]string, 0, len(claims.Roles))
	for _, role := range claims.Roles {
		if role != auth.RoleAdmin {
			roles = append(roles, role)
		}
	}
	if user.IsAdmin {
		roles = append(roles, auth.RoleAdmin)
	}
	respondJSON(w, http.StatusOK, meResponse{
		Subject: claims.Subject,
		Email:   claims.Email,
		Roles:   roles,
	})
}
