package proxy

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestEmployeeWorkerSocketDial(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "catalog.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	ts.Listener = l
	ts.Start()
	defer ts.Close()
	old := employeeWorkerSocket
	employeeWorkerSocket = sock
	defer func() { employeeWorkerSocket = old }()

	for _, tc := range []struct {
		name            string
		mode, auth, reg string
		wantSocket      bool
	}{
		{"single registration", "", "", "odoo-catalog-staging-user-pilot", true},
		{"multi keycloak", "multi", "keycloak", "odoo-employee-staging", true},
		{"multi keycloak no registration", "multi", "keycloak", "", true},
		{"unconfigured", "", "", "", false},
		{"multi wrong auth", "multi", "x", "", false},
	} {
		t.Setenv("ARC_RELAY_EMPLOYEE_MODE", tc.mode)
		t.Setenv("ARC_RELAY_EMPLOYEE_AUTH", tc.auth)
		t.Setenv("ARC_RELAY_EMPLOYEE_REGISTRATION", tc.reg)
		p := NewHTTPProxy("http://employee-catalog/mcp")
		resp, err := p.httpClient.Post("http://employee-catalog/mcp", "application/json", nil)
		if tc.wantSocket {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
				continue
			}
			_ = resp.Body.Close()
		} else if err == nil {
			_ = resp.Body.Close()
			t.Errorf("%s: dialed the socket", tc.name)
		}
	}
}
