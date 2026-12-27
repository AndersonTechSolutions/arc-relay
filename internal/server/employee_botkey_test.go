package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

// Bots use a Relay API key bearer on the shared employee registration. The
// chain below is the production one: ingress, MCPAuth, key gate, grant check,
// origin stamp.
func TestSharedEmployeeBotKey(t *testing.T) {
	const base = "https://relay.example"
	const name = "odoo-employee-production"
	db := testutil.OpenTestDB(t)
	users := store.NewUserStore(db)
	tokens := store.NewOAuthTokenStore(db)
	profiles := store.NewProfileStore(db)
	s := &Server{profileStore: profiles}
	if _, err := db.Exec(`INSERT INTO servers (id,name,display_name,server_type,config,status,created_at,updated_at) VALUES ('s',?,'employee','http','{}','stopped',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, name); err != nil {
		t.Fatal(err)
	}
	profile, err := profiles.Create("bot-andy", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = profiles.SetPermission(profile.ID, "s", "tool", "shipping_quote"); err != nil {
		t.Fatal(err)
	}
	bot, err := users.CreateWithAccessLevel("andy", "test-only", "user", "read", &profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := users.CreateWithAccessLevel("root", "test-only", "admin", "admin", &profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	botKey, _, err := users.CreateAPIKey(bot.ID, "andy-bot", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	adminKey, _, err := users.CreateAPIKey(admin.ID, "root-key", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const oauth = "local-test-access"
	if err = tokens.Create(fmt.Sprintf("%x", sha256.Sum256([]byte(oauth))), bot.ID, "client", "mcp", base+"/mcp/"+name, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	var stamped map[string]string
	terminal := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !employeeKeyAllowed(r, name) {
			w.WriteHeader(403)
			return
		}
		req := &mcp.Request{Method: "tools/call", Params: []byte(`{"name":"shipping_quote","arguments":{},"_meta":{"andersontech/relayOrigin":{"relay_user_id":"fake"}}}`)}
		if !s.employeeCallAllowed(r, "s", req) {
			w.WriteHeader(403)
			return
		}
		if err := attachCommunicationsOrigin(r, name, req); err != nil {
			t.Fatal(err)
		}
		var p struct {
			Meta map[string]map[string]string `json:"_meta"`
		}
		_ = json.Unmarshal(req.Params, &p)
		stamped = p.Meta["andersontech/relayOrigin"]
		w.WriteHeader(200)
	})
	ingress, err := employeeIngress(MCPAuth(users, tokens, base)(terminal), base, name)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token string) int {
		stamped = nil
		r := httptest.NewRequest(method, base+path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		ingress.ServeHTTP(w, r)
		return w.Code
	}

	if c := do("POST", "/mcp/"+name, botKey); c != 200 || stamped["relay_user_id"] != bot.ID || stamped["relay_username"] != "andy" || stamped["relay_credential"] != "andy-bot" {
		t.Fatalf("bot key: %d %v", c, stamped)
	}
	if c := do("POST", "/mcp/"+name, adminKey); c != 403 || stamped != nil {
		t.Fatalf("admin key: %d %v", c, stamped)
	}
	if c := do("POST", "/mcp/"+name, "bogus"); c != 401 {
		t.Fatalf("bogus key: %d", c)
	}
	for _, path := range []string{"/api/servers", "/api/users/" + bot.ID, "/mcp/memory", "/mcp/other", "/api/memory/ingest"} {
		for _, method := range []string{"GET", "POST"} {
			if c := do(method, path, botKey); c != 404 {
				t.Errorf("%s %s: %d", method, path, c)
			}
		}
	}
	if c := do("POST", "/mcp/"+name, oauth); c != 200 || stamped["relay_user_id"] != bot.ID || stamped["relay_credential"] != "" {
		t.Fatalf("oauth: %d %v", c, stamped)
	}

	// The real handler refuses an admin key before touching its stores.
	r := httptest.NewRequest("POST", base+"/mcp/"+name, nil)
	r = r.WithContext(WithAPIKey(WithUser(r.Context(), admin), &store.APIKey{ID: "k"}))
	w := httptest.NewRecorder()
	s.handleMCPProxy(w, r)
	if w.Code != 403 {
		t.Fatalf("handler admin key: %d", w.Code)
	}
}
