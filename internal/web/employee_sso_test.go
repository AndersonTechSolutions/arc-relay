package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/comma-compliance/arc-relay/internal/config"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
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

func newMultiSSO(t *testing.T) (*Handlers, *store.User, employeeFlow) {
	t.Helper()
	db := testutil.OpenTestDB(t)
	if _, err := db.Exec(`INSERT INTO agent_profiles(id,name) VALUES('p','p')`); err != nil {
		t.Fatal(err)
	}
	users := store.NewUserStore(db)
	u, err := users.Create("pending", "pw", "user")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Auth.SessionSecret = "s"
	t.Setenv("ARC_RELAY_EMPLOYEE_MODE", "multi")
	t.Setenv("ARC_RELAY_EMPLOYEE_AUTH", "keycloak")
	return &Handlers{cfg: cfg, users: users, sessionStore: store.NewSessionStore(db), csrfSecret: []byte("s")}, u, employeeFlow{nonce: "n1"}
}

func TestEmployeeSSOMulti(t *testing.T) {
	h, u, flow := newMultiSSO(t)
	// Multi mode needs neither registration, username, subject nor email env.
	w := httptest.NewRecorder()
	h.handleLogin(w, httptest.NewRequest("GET", "/login?next=%2Fauthorize%3Fclient_id%3Dtest", nil))
	if loc, err := w.Result().Location(); err != nil || w.Code != 302 || loc.Host != "login.andersontechsolutions.com" {
		t.Fatal("multi mode should redirect to Keycloak without registration env", w.Code)
	}
	id := &oidc.IDToken{Subject: "sub-1", Nonce: "n1"}
	claims := employeeClaims{"Pending@andersontechsolutions.com", true}
	expectDenied(t, h, id, claims, flow, "not_linked")
	if err := h.users.LinkIdentity(u.ID, "keycloak", "sub-1", "pending@andersontechsolutions.com"); err != nil {
		t.Fatal(err)
	}
	expectDenied(t, h, id, claims, flow, "no_profile")
	if err := h.users.UpdateProfile(u.ID, ptr("p")); err != nil {
		t.Fatal(err)
	}
	if got, d := h.resolveEmployee(id, claims, flow); d != nil || got == nil || got.ID != u.ID {
		t.Fatal("linked employee should resolve")
	}
	bad := map[string]func() (*oidc.IDToken, employeeClaims, employeeFlow){
		"wrong subject": func() (*oidc.IDToken, employeeClaims, employeeFlow) {
			return &oidc.IDToken{Subject: "sub-2", Nonce: "n1"}, claims, flow
		},
		"empty subject": func() (*oidc.IDToken, employeeClaims, employeeFlow) { return &oidc.IDToken{Nonce: "n1"}, claims, flow },
		"wrong nonce": func() (*oidc.IDToken, employeeClaims, employeeFlow) {
			return &oidc.IDToken{Subject: "sub-1", Nonce: "x"}, claims, flow
		},
		"unverified": func() (*oidc.IDToken, employeeClaims, employeeFlow) {
			return id, employeeClaims{claims.Email, false}, flow
		},
		"other domain": func() (*oidc.IDToken, employeeClaims, employeeFlow) {
			return id, employeeClaims{"pending@example.com", true}, flow
		},
		"email mismatch": func() (*oidc.IDToken, employeeClaims, employeeFlow) {
			return id, employeeClaims{"someone@andersontechsolutions.com", true}, flow
		},
	}
	want := map[string]string{"wrong subject": "not_linked", "empty subject": "invalid_token", "wrong nonce": "invalid_token",
		"unverified": "email_not_verified", "other domain": "not_company_email", "email mismatch": "email_changed"}
	for name, f := range bad {
		i, c, fl := f()
		expectDenied(t, h, i, c, fl, want[name])
	}
	if err := h.users.RetireIdentityUser(u.ID); err != nil {
		t.Fatal(err)
	}
	expectDenied(t, h, id, claims, flow, "disabled")
}

func expectDenied(t *testing.T, h *Handlers, id *oidc.IDToken, c employeeClaims, f employeeFlow, code string) {
	t.Helper()
	u, d := h.resolveEmployee(id, c, f)
	if u != nil || d == nil || d.code != code {
		t.Fatalf("want denial %q, got user %v denial %v", code, u, d)
	}
}

// The page must tell an expired sign-in apart from one Keycloak refused.
func TestEmployeeSSODenialPages(t *testing.T) {
	h, _, _ := newMultiSSO(t)
	state, v := h.employeeFlows.start("/authorize?x")
	v.expires = time.Now().Add(-time.Minute)
	h.employeeFlows.pending[state] = v
	for name, c := range map[string]struct{ url, cookie, want string }{
		"expired":   {"/login?code=c&state=" + state, v.browser, denyExpired.text},
		"no cookie": {"/login?code=c&state=" + state, "", denyExpired.text},
		"cancelled": {"/login?error=access_denied&state=" + state, v.browser, denyCancelled.text},
		"bad next":  {"/login?next=https%3A%2F%2Fevil.example", "", denyRequest.text},
	} {
		r := httptest.NewRequest("GET", c.url, nil)
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: flowCookie, Value: c.cookie})
		}
		w := httptest.NewRecorder()
		h.handleLogin(w, r)
		if w.Code != 403 || strings.TrimSpace(w.Body.String()) != c.want {
			t.Fatal(name, w.Code, w.Body.String())
		}
	}
}

func TestEmployeeSSOMultiConfig(t *testing.T) {
	h, _, _ := newTestHandlers(t)
	for name, env := range map[string][2]string{
		"multi without keycloak": {"multi", ""},
		"unknown mode":           {"bogus", "keycloak"},
	} {
		t.Setenv("ARC_RELAY_EMPLOYEE_MODE", env[0])
		t.Setenv("ARC_RELAY_EMPLOYEE_AUTH", env[1])
		w := httptest.NewRecorder()
		h.handleLogin(w, httptest.NewRequest("GET", "/login", nil))
		if w.Code != 503 {
			t.Fatal(name, w.Code)
		}
	}
	// Multi mode refuses non-GET and a missing/foreign next.
	t.Setenv("ARC_RELAY_EMPLOYEE_MODE", "multi")
	t.Setenv("ARC_RELAY_EMPLOYEE_AUTH", "keycloak")
	for _, req := range []*http.Request{
		httptest.NewRequest("POST", "/login?next=%2Fauthorize%3Fx", nil),
		httptest.NewRequest("GET", "/login", nil),
		httptest.NewRequest("GET", "/login?next=https%3A%2F%2Fevil.example", nil),
	} {
		w := httptest.NewRecorder()
		h.handleLogin(w, req)
		if w.Code != 403 {
			t.Fatal(req.Method, req.URL, w.Code)
		}
	}
	// Single mode is unchanged: without SUBJECT/EMAIL the SSO path is denied.
	t.Setenv("ARC_RELAY_EMPLOYEE_MODE", "single")
	t.Setenv("ARC_RELAY_EMPLOYEE_REGISTRATION", "odoo-catalog-staging-user-pilot")
	w := httptest.NewRecorder()
	h.handleLogin(w, httptest.NewRequest("GET", "/login?next=%2Fauthorize%3Fx", nil))
	if w.Code != 403 {
		t.Fatal("single mode without subject should deny", w.Code)
	}
}

func ptr(s string) *string { return &s }
