package web

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEmployeeSetup(t *testing.T) {
	h, _, _ := newTestHandlers(t)
	employee, err := h.users.Create("employee", "unused", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err = h.users.SetMustChangePassword(employee.ID, true); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARC_RELAY_EMPLOYEE_REGISTRATION", "odoo-catalog-staging-user-pilot")
	t.Setenv("ARC_RELAY_EMPLOYEE_USERNAME", employee.Username)
	t.Setenv("ARC_RELAY_EMPLOYEE_ID", employee.ID)
	t.Setenv("ARC_RELAY_EMPLOYEE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(public))
	send := func(id string, delta int64, want int) {
		exp := strconv.FormatInt(time.Now().Unix()+delta, 10)
		sig := ed25519.Sign(private, []byte("employee-setup-v1|odoo-catalog-staging-user-pilot|employee|"+id+"|"+exp))
		data := url.Values{"invitation": {exp + "." + base64.RawURLEncoding.EncodeToString(sig)}, "password": {"local-only-test"}, "confirm": {"local-only-test"}}
		req := httptest.NewRequest("POST", "/login?setup=1", strings.NewReader(data.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.handleLogin(w, req)
		if w.Code != want {
			t.Fatalf("expected %d got %d", want, w.Code)
		}
	}
	send("other", 600, 403)
	send(employee.ID, -60, 403)
	send(employee.ID, 600, 200)
	send(employee.ID, 600, 403)
	u, err := h.users.Authenticate("employee", "local-only-test")
	if err != nil || u == nil || u.MustChangePassword {
		t.Fatal("activation")
	}
}
