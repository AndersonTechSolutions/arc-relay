package server

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

func TestEmployeeOAuthProfileChange(t *testing.T) {
	db := testutil.OpenTestDB(t)
	users := store.NewUserStore(db)
	tokens := store.NewOAuthTokenStore(db)
	profiles := store.NewProfileStore(db)
	s := &Server{profileStore: profiles}
	const name = "odoo-catalog-staging-user-a"
	const resource = "https://relay.example/mcp/" + name
	if _, err := db.Exec(`INSERT INTO servers (id,name,display_name,server_type,config,status,created_at,updated_at) VALUES ('s',?,'catalog','stdio','{}','stopped',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, name); err != nil {
		t.Fatal(err)
	}
	profile, err := profiles.Create("catalog-reader", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = profiles.SetPermission(profile.ID, "s", "tool", "product_search"); err != nil {
		t.Fatal(err)
	}
	employee, err := users.CreateWithAccessLevel("employee", "test-only", "user", "read", &profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	const token = "local-test-access"
	if err = tokens.Create(fmt.Sprintf("%x", sha256.Sum256([]byte(token))), employee.ID, "test-client", "mcp", resource, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	handler := MCPAuth(users, tokens, "https://relay.example")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := &mcp.Request{Method: "tools/call", Params: []byte(`{"name":"product_search","arguments":{}}`)}
		if !s.employeeCallAllowed(r, "s", req) {
			w.WriteHeader(403)
			return
		}
		if err := attachCommunicationsOrigin(r, name, req); err != nil {
			t.Fatal(err)
		}
		if UserFromContext(r.Context()).ID != employee.ID || APIKeyFromContext(r.Context()) != nil {
			t.Fatal("expected OAuth employee")
		}
		w.WriteHeader(200)
	}))
	for _, want := range []int{200, 403} {
		r := httptest.NewRequest("POST", resource, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		if response.Code != want {
			t.Fatalf("expected %d, got %d", want, response.Code)
		}
		if err := users.UpdateProfile(employee.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
}
