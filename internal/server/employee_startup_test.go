package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/config"
)

func startupServer() *Server {
	return &Server{cfg: &config.Config{Server: config.ServerConfig{BaseURL: "https://mcp.example"}}}
}

func TestEmployeeStartupMulti(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, reg := range []string{"odoo-employee-staging", "odoo-employee-production"} {
		srv := &http.Server{Handler: next}
		if err := startupServer().employeeStartup(srv, "multi", "keycloak", reg, true); err != nil {
			t.Fatalf("%s: %v", reg, err)
		}
		for url, want := range map[string]int{
			"/mcp/" + reg:  204,
			"/mcp/other":   404,
			"/api/servers": 404,
			"/.well-known/oauth-protected-resource/mcp/" + reg: 204,
		} {
			r := httptest.NewRequest("POST", "https://mcp.example"+url, nil)
			if url[:6] == "/.well" {
				r.Method = "GET"
			}
			w := httptest.NewRecorder()
			srv.Handler.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("%s %s: %d want %d", reg, url, w.Code, want)
			}
		}
		// Public UI is not exposed.
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, httptest.NewRequest("GET", "https://mcp.example/", nil))
		if w.Code != 404 {
			t.Errorf("root: %d", w.Code)
		}
	}
}

func TestEmployeeStartupMultiRejects(t *testing.T) {
	for _, tc := range []struct {
		name, auth, reg string
		set             bool
	}{
		{"no registration", "keycloak", "", false},
		{"empty registration", "keycloak", "", true},
		{"no auth", "", "odoo-employee-staging", true},
		{"wrong auth", "password", "odoo-employee-staging", true},
		{"per-user registration", "keycloak", "odoo-catalog-staging-user-pilot", true},
		{"unknown registration", "keycloak", "odoo-employee-dev", true},
	} {
		srv := &http.Server{}
		if err := startupServer().employeeStartup(srv, "multi", tc.auth, tc.reg, tc.set); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	if err := startupServer().employeeStartup(&http.Server{}, "bogus", "keycloak", "odoo-employee-staging", true); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestEmployeeStartupMultiSkipsRetirement(t *testing.T) {
	// No ARC_RELAY_EMPLOYEE_ID / revoke token: single mode would fail here.
	t.Setenv("ARC_RELAY_EMPLOYEE_ID", "")
	t.Setenv("ARC_RELAY_EMPLOYEE_REVOKE_TOKEN_FILE", "")
	if err := startupServer().employeeStartup(&http.Server{Handler: http.NotFoundHandler()}, "multi", "keycloak", "odoo-employee-staging", true); err != nil {
		t.Fatal(err)
	}
	if err := startupServer().employeeStartup(&http.Server{Handler: http.NotFoundHandler()}, "single", "", "odoo-catalog-staging-user-pilot", true); err == nil {
		t.Fatal("single mode without employee id must still fail")
	}
}

func TestEmployeeStartupSingleUnchanged(t *testing.T) {
	// No registration: nothing wrapped.
	h := http.NotFoundHandler()
	srv := &http.Server{Handler: h}
	if err := startupServer().employeeStartup(srv, "", "", "", false); err != nil || srv.ReadTimeout != 0 {
		t.Fatal("plain relay must be untouched", err)
	}
	// Shared registration is not valid outside multi mode.
	for _, mode := range []string{"", "single"} {
		if err := startupServer().employeeStartup(&http.Server{Handler: h}, mode, "", "odoo-employee-staging", true); err == nil {
			t.Errorf("mode %q accepted shared registration", mode)
		}
	}
}
