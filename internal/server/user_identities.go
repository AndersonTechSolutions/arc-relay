package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/comma-compliance/arc-relay/internal/store"
)

const employeeEmailDomain = "@andersontechsolutions.com"

// handleUserByID serves the admin-only identity routes:
//
//	POST   /api/users/<id>/identities  {"subject","email"[,"provider"]}  link
//	DELETE /api/users/<id>/identities  {"subject"[,"provider"]}          unlink
//	POST   /api/users/<id>/retire                                        multi-mode retirement
func (s *Server) handleUserByID(w http.ResponseWriter, r *http.Request) {
	if !requireAdminAccess(w, r) {
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/users/"), "/")
	if len(parts) != 2 || parts[0] == "" {
		jsonError(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	id, action := parts[0], parts[1]
	switch {
	case action == "identities" && r.Method == http.MethodPost:
		s.linkIdentity(w, r, id)
	case action == "identities" && r.Method == http.MethodDelete:
		s.unlinkIdentity(w, r, id)
	case action == "retire" && r.Method == http.MethodPost:
		s.retireIdentityUser(w, id)
	case action == "identities" || action == "retire":
		jsonError(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	default:
		jsonError(w, `{"error":"not found"}`, http.StatusNotFound)
	}
}

type identityBody struct {
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
	Email    string `json:"email"`
}

func readIdentityBody(w http.ResponseWriter, r *http.Request) (identityBody, bool) {
	var b identityBody
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil {
		jsonError(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
		return b, false
	}
	if b.Provider == "" {
		b.Provider = "keycloak"
	}
	b.Subject = strings.TrimSpace(b.Subject)
	if b.Provider != "keycloak" || b.Subject == "" {
		jsonError(w, `{"error":"provider must be keycloak and subject is required"}`, http.StatusBadRequest)
		return b, false
	}
	return b, true
}

func (s *Server) linkIdentity(w http.ResponseWriter, r *http.Request, userID string) {
	b, ok := readIdentityBody(w, r)
	if !ok {
		return
	}
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(b.Email)), employeeEmailDomain) {
		jsonError(w, `{"error":"email must be an `+employeeEmailDomain+` address"}`, http.StatusBadRequest)
		return
	}
	u, err := s.users.Get(userID)
	if err != nil {
		jsonError(w, `{"error":"failed to look up user"}`, http.StatusInternalServerError)
		return
	}
	if u == nil || u.Role != "user" {
		jsonError(w, `{"error":"user not found"}`, http.StatusNotFound)
		return
	}
	switch err := s.users.LinkIdentity(userID, b.Provider, b.Subject, b.Email); {
	case errors.Is(err, store.ErrIdentityTaken):
		jsonError(w, `{"error":"identity already linked to another user"}`, http.StatusConflict)
	case errors.Is(err, store.ErrUserNotFound):
		jsonError(w, `{"error":"user not found"}`, http.StatusNotFound)
	case err != nil:
		jsonError(w, `{"error":"failed to link identity"}`, http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) unlinkIdentity(w http.ResponseWriter, r *http.Request, userID string) {
	b, ok := readIdentityBody(w, r)
	if !ok {
		return
	}
	removed, err := s.users.UnlinkIdentity(userID, b.Provider, b.Subject)
	if err != nil {
		jsonError(w, `{"error":"failed to unlink identity"}`, http.StatusInternalServerError)
		return
	}
	if !removed {
		jsonError(w, `{"error":"identity not found"}`, http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// retireIdentityUser disables one employee's identities and revokes their
// sessions and OAuth tokens. Only meaningful in multi mode, where the relay
// is shared and cannot be shut off per employee.
func (s *Server) retireIdentityUser(w http.ResponseWriter, userID string) {
	switch err := s.users.RetireIdentityUser(userID); {
	case errors.Is(err, store.ErrUserNotFound):
		jsonError(w, `{"error":"user not found"}`, http.StatusNotFound)
	case err != nil:
		jsonError(w, `{"error":"failed to retire user"}`, http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
