package web

import (
	"github.com/coreos/go-oidc/v3/oidc"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEmployeeSSO(t *testing.T) {
	h, _, _ := newTestHandlers(t)
	t.Setenv("ARC_RELAY_EMPLOYEE_REGISTRATION", "odoo-catalog-staging-user-pilot")
	t.Setenv("ARC_RELAY_EMPLOYEE_AUTH", "keycloak")
	t.Setenv("ARC_RELAY_EMPLOYEE_SUBJECT", "employee-subject")
	t.Setenv("ARC_RELAY_EMPLOYEE_EMAIL", "staff@andersontechsolutions.com")
	w := httptest.NewRecorder()
	h.handleLogin(w, httptest.NewRequest("GET", "/login?next=%2Fauthorize%3Fclient_id%3Dtest", nil))
	u, err := w.Result().Location()
	if err != nil || w.Code != 302 || u.Scheme != "https" || u.Host != "login.andersontechsolutions.com" || u.Path != "/realms/andersontech/protocol/openid-connect/auth" || u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("nonce") == "" {
		t.Fatal("expected Keycloak PKCE redirect")
	}
	state := u.Query().Get("state")
	if _, ok := h.employeeFlows.take(state, "different"); ok {
		t.Fatal("wrong browser")
	}
	flow, ok := h.employeeFlows.take(state, w.Result().Cookies()[0].Value)
	if !ok || flow.next != "/authorize?client_id=test" {
		t.Fatal("continuation")
	}
	if _, ok := h.employeeFlows.take(state, flow.browser); ok {
		t.Fatal("state reused")
	}
	id := &oidc.IDToken{Subject: "employee-subject", Nonce: flow.nonce}
	claims := employeeClaims{"staff@andersontechsolutions.com", true}
	if !matchesEmployee(id, claims, flow) {
		t.Fatal("valid employee")
	}
	claims.Verified = false
	if matchesEmployee(id, claims, flow) {
		t.Fatal("unverified")
	}
	claims.Verified = true
	id.Subject = "other"
	if matchesEmployee(id, claims, flow) {
		t.Fatal("wrong subject")
	}
	state, v := h.employeeFlows.start("/authorize?test")
	v.expires = time.Now().Add(-time.Minute)
	h.employeeFlows.pending[state] = v
	if _, ok := h.employeeFlows.take(state, v.browser); ok {
		t.Fatal("expired")
	}
	for _, method := range []string{"GET", "POST"} {
		w = httptest.NewRecorder()
		h.handleLogin(w, httptest.NewRequest(method, "/login?setup=1", nil))
		if w.Code != 403 {
			t.Fatal("local setup should be off")
		}
	}
}
