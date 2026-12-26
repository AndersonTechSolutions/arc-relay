package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

func TestUserIdentityAPI(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	s := &Server{users: us}
	alice, _ := us.Create("alice", "pw", "user")
	bob, _ := us.Create("bob", "pw", "user")
	root, _ := us.Create("root", "pw", "admin")
	admin := &store.User{ID: root.ID, Username: "root", Role: "admin", AccessLevel: "admin"}
	plain := &store.User{ID: alice.ID, Username: "alice", Role: "user", AccessLevel: "write"}

	do := func(u *store.User, method, path, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if u != nil {
			r = r.WithContext(WithUser(r.Context(), u))
		}
		w := httptest.NewRecorder()
		s.handleUserByID(w, r)
		return w.Code
	}
	link := `{"subject":"sub-a","email":"alice@andersontechsolutions.com"}`
	p := "/api/users/" + alice.ID + "/identities"
	for name, tc := range map[string]struct {
		u    *store.User
		want int
	}{"anonymous": {nil, 401}, "non-admin": {plain, 403}} {
		if got := do(tc.u, "POST", p, link); got != tc.want {
			t.Fatalf("%s: got %d want %d", name, got, tc.want)
		}
	}
	if got := do(admin, "POST", p, link); got != http.StatusNoContent {
		t.Fatalf("link: %d", got)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-a", "alice@andersontechsolutions.com"); u == nil || u.ID != alice.ID {
		t.Fatal("identity not stored")
	}
	for name, tc := range map[string]struct {
		path, body string
		want       int
	}{
		"taken":          {"/api/users/" + bob.ID + "/identities", link, 409},
		"unknown user":   {"/api/users/nope/identities", link, 404},
		"admin target":   {"/api/users/" + root.ID + "/identities", link, 404},
		"foreign domain": {p, `{"subject":"s","email":"a@example.com"}`, 400},
		"no subject":     {p, `{"email":"alice@andersontechsolutions.com"}`, 400},
		"bad provider":   {p, `{"provider":"x","subject":"s","email":"alice@andersontechsolutions.com"}`, 400},
		"unknown field":  {p, `{"subject":"s","email":"alice@andersontechsolutions.com","x":1}`, 400},
		"bad json":       {p, `{`, 400},
	} {
		if got := do(admin, "POST", tc.path, tc.body); got != tc.want {
			t.Fatalf("%s: got %d want %d", name, got, tc.want)
		}
	}
	if got := do(plain, "DELETE", p, `{"subject":"sub-a"}`); got != 403 {
		t.Fatalf("non-admin unlink: %d", got)
	}
	if got := do(admin, "DELETE", "/api/users/"+bob.ID+"/identities", `{"subject":"sub-a"}`); got != 404 {
		t.Fatalf("unlink other user's identity: %d", got)
	}
	if got := do(admin, "DELETE", p, `{"subject":"sub-a"}`); got != 204 {
		t.Fatalf("unlink: %d", got)
	}
	if got := do(admin, "DELETE", p, `{"subject":"sub-a"}`); got != 404 {
		t.Fatalf("unlink twice: %d", got)
	}
	if got := do(admin, "GET", p, ""); got != 405 {
		t.Fatalf("method: %d", got)
	}
	if got := do(admin, "POST", "/api/users/"+alice.ID, ""); got != 404 {
		t.Fatalf("bare user path: %d", got)
	}

	// Retire: admin only, scoped to one user.
	_ = us.LinkIdentity(alice.ID, "keycloak", "sub-a", "alice@andersontechsolutions.com")
	_ = us.LinkIdentity(bob.ID, "keycloak", "sub-b", "bob@andersontechsolutions.com")
	if got := do(plain, "POST", "/api/users/"+alice.ID+"/retire", ""); got != 403 {
		t.Fatalf("non-admin retire: %d", got)
	}
	if got := do(admin, "POST", "/api/users/"+alice.ID+"/retire", ""); got != 204 {
		t.Fatalf("retire: %d", got)
	}
	if got := do(admin, "POST", "/api/users/nope/retire", ""); got != 404 {
		t.Fatalf("retire unknown: %d", got)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-a", "alice@andersontechsolutions.com"); u != nil {
		t.Fatal("alice still resolves")
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-b", "bob@andersontechsolutions.com"); u == nil {
		t.Fatal("bob affected")
	}
}

func TestSharedEmployeeRegistrationOrigin(t *testing.T) {
	for _, name := range []string{"odoo-employee-production", "odoo-employee-staging"} {
		testCommunicationsOrigin(t, name, `{"name":"lookup","arguments":{"body":"unchanged"},"_meta":{"progressToken":"p","andersontech/relayOrigin":{"relay_user_id":"fake"}}}`)
	}
	for _, name := range []string{"odoo-employee", "odoo-employee-prod", "odoo-employee-production-user-a", "odoo-employee-staging-x", "xodoo-employee-production", "odoo-employee-production2"} {
		if odooOriginRegistration(name) {
			t.Errorf("unexpected registration %s", name)
		}
	}
}

func TestSharedEmployeeToolsListOrigin(t *testing.T) {
	for _, name := range []string{"odoo-employee-production", "odoo-employee-staging"} {
		r := httptest.NewRequest("POST", "/", nil)
		r = r.WithContext(WithAPIKey(WithUser(r.Context(), &store.User{ID: "u-1_a", Username: "ian"}), &store.APIKey{ID: "k", Name: "Agent"}))
		for _, params := range []string{"", "null", `{"cursor":"c"}`} {
			req := &mcp.Request{Method: "tools/list", Params: []byte(params)}
			if err := attachCommunicationsOrigin(r, name, req); err != nil {
				t.Fatal(err)
			}
			var d struct {
				Meta struct {
					Origin map[string]string `json:"andersontech/relayOrigin"`
				} `json:"_meta"`
			}
			if err := json.Unmarshal(req.Params, &d); err != nil || d.Meta.Origin["relay_user_id"] != "u-1_a" || d.Meta.Origin["relay_username"] != "ian" || d.Meta.Origin["relay_key_id"] != "k" || d.Meta.Origin["relay_credential"] != "Agent" {
				t.Fatal(name, params, string(req.Params), err)
			}
		}
		bad := httptest.NewRequest("POST", "/", nil)
		bad = bad.WithContext(WithUser(bad.Context(), &store.User{ID: "bad id/../", Username: "ian"}))
		if attachCommunicationsOrigin(bad, name, &mcp.Request{Method: "tools/list"}) == nil {
			t.Fatal("malformed relay user id must be refused")
		}
	}
}

func TestSharedEmployeeGrantsAndDiscovery(t *testing.T) {
	db := testutil.OpenTestDB(t)
	s := &Server{profileStore: store.NewProfileStore(db)}
	if _, err := db.Exec(`INSERT INTO servers (id,name,display_name,server_type,config,status,created_at,updated_at) VALUES ('s','odoo-employee-production','Employee','http','{}','stopped',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	pa, err := s.profileStore.Create("a", "")
	if err != nil {
		t.Fatal(err)
	}
	pb, err := s.profileStore.Create("b", "")
	if err != nil {
		t.Fatal(err)
	}
	padmin, err := s.profileStore.Create("admin-profile", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.profileStore.SetPermission(pa.ID, "s", "tool", "x"); err != nil {
		t.Fatal(err)
	}
	call := func(u *store.User) bool {
		r := httptest.NewRequest("POST", "/", nil)
		r = r.WithContext(WithUser(r.Context(), u))
		return s.employeeCallAllowed(r, "s", &mcp.Request{Method: "tools/call", Params: json.RawMessage(`{"name":"x"}`)})
	}
	a := &store.User{ID: "a", Username: "a", Role: "user", ProfileID: &pa.ID}
	b := &store.User{ID: "b", Username: "b", Role: "user", ProfileID: &pb.ID}
	adm := &store.User{ID: "r", Username: "root", Role: "admin", ProfileID: &padmin.ID}
	if !employeeScoped("odoo-employee-production") || !employeeScoped("odoo-employee-staging") || employeeScoped("odoo-employee") {
		t.Fatal("shared names must be employee scoped")
	}
	if !call(a) {
		t.Fatal("granted user denied")
	}
	if call(b) {
		t.Fatal("ungranted user allowed")
	}
	if call(adm) {
		t.Fatal("admin without explicit grant allowed")
	}
	tools := `{"tools":[{"name":"x"},{"name":"y"}]}`
	names := func(u *store.User) string {
		return string(s.filterProfileList(&mcp.Response{Result: json.RawMessage(tools)}, "tools/list", u, "s", true).Result)
	}
	if got := names(a); got != `{"tools":[{"name":"x"}]}` {
		t.Fatal("granted discovery", got)
	}
	if got := names(b); got != `{"tools":[]}` {
		t.Fatal("ungranted discovery", got)
	}
	if got := names(adm); got != `{"tools":[]}` {
		t.Fatal("admin discovery without grant", got)
	}
}
