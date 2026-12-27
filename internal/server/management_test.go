package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/comma-compliance/arc-relay/internal/config"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

const testMgmtToken = "0123456789abcdef0123456789abcdef-token"

func tokenFile(t *testing.T, content string, perm os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mgmt.token")
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatal(err)
	}
	return p
}

// useToken points the Relay's fixed token path at a test file for this test.
func useToken(t *testing.T, path string) string {
	t.Helper()
	prev := managementTokenPath
	managementTokenPath = path
	t.Cleanup(func() { managementTokenPath = prev })
	return path
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestManagementStartupRefusals(t *testing.T) {
	good := tokenFile(t, testMgmtToken+"\n", 0o600)
	missing := filepath.Join(t.TempDir(), "none")
	cases := []struct {
		name, mode, public, addr, file string
	}{
		{"single mode", "single", "0.0.0.0:8080", "127.0.0.1:9090", good},
		{"no mode", "", "0.0.0.0:8080", "127.0.0.1:9090", good},
		{"same address", "multi", "127.0.0.1:8080", "127.0.0.1:8080", good},
		{"wildcard public overlaps", "multi", "0.0.0.0:8080", "127.0.0.1:8080", good},
		{"empty host public overlaps", "multi", ":8080", "10.0.0.5:8080", good},
		{"wildcard management overlaps", "multi", "127.0.0.1:8080", "0.0.0.0:8080", good},
		{"ipv6 wildcard overlaps", "multi", "127.0.0.1:8080", "[::]:8080", good},
		{"unparseable address", "multi", "0.0.0.0:8080", "9090", good},
		{"missing token file", "multi", "0.0.0.0:8080", "127.0.0.1:9090", missing},
		{"short token", "multi", "0.0.0.0:8080", "127.0.0.1:9090", tokenFile(t, "short", 0o600)},
		{"world-readable token", "multi", "0.0.0.0:8080", "127.0.0.1:9090", tokenFile(t, testMgmtToken, 0o644)},
		{"world-writable token", "multi", "0.0.0.0:8080", "127.0.0.1:9090", tokenFile(t, testMgmtToken, 0o602)},
		{"address without token", "multi", "0.0.0.0:8080", "127.0.0.1:9090", ""},
		{"token without address", "multi", "0.0.0.0:8080", "", good},
		{"token path outside the mount", "multi", "0.0.0.0:8080", "127.0.0.1:9090", "/etc/passwd"},
	}
	prev := managementTokenPath
	defer func() { managementTokenPath = prev }()
	for _, tc := range cases {
		managementTokenPath = tc.file
		if tc.name == "token path outside the mount" {
			managementTokenPath = good
		}
		srv, err := (&Server{}).managementStartup(&http.Server{}, tc.mode, tc.public, tc.addr, tc.file)
		if err == nil {
			if srv != nil {
				_ = srv.Close()
			}
			t.Errorf("%s: accepted", tc.name)
		}
	}
	// Single-user mode with nothing configured is unchanged.
	if srv, err := (&Server{}).managementStartup(&http.Server{}, "single", "0.0.0.0:8080", "", ""); srv != nil || err != nil {
		t.Fatalf("unconfigured single mode: %v %v", srv, err)
	}
	if srv, err := (&Server{}).managementStartup(&http.Server{}, "", "0.0.0.0:8080", "", ""); srv != nil || err != nil {
		t.Fatalf("unconfigured default mode: %v %v", srv, err)
	}
}

func TestManagementStartupListens(t *testing.T) {
	addr := freeAddr(t)
	tf := useToken(t, tokenFile(t, testMgmtToken, 0o640))
	srv, err := (&Server{}).managementStartup(&http.Server{}, "multi", "127.0.0.1:1", addr, tf)
	if err != nil || srv == nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = srv.Close() }()
	resp, err := http.Get("http://" + addr + "/manage/v1/people")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("no token: %d", resp.StatusCode)
	}
}

func mgmtFixture(t *testing.T) (*Server, http.Handler, *store.UserStore) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	s := &Server{users: us, profileStore: store.NewProfileStore(db), cfg: &config.Config{}}
	return s, s.managementHandler(testMgmtToken), us
}

func mgmtDo(h http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestManagementAuthAndSurface(t *testing.T) {
	_, h, _ := mgmtFixture(t)
	for name, tc := range map[string]struct {
		token, path string
		want        int
	}{
		"no token":    {"", "/manage/v1/people", 401},
		"wrong token": {testMgmtToken + "x", "/manage/v1/people", 401},
		"good token":  {testMgmtToken, "/manage/v1/people", 200},
		// Nothing but the people API exists on this listener, with or without a token.
		"ui root":       {testMgmtToken, "/", 404},
		"login":         {testMgmtToken, "/login", 404},
		"authorize":     {testMgmtToken, "/authorize", 404},
		"token":         {testMgmtToken, "/token", 404},
		"register":      {testMgmtToken, "/register", 404},
		"mcp":           {testMgmtToken, "/mcp/odoo-employee-production", 404},
		"oauth meta":    {testMgmtToken, "/.well-known/oauth-authorization-server", 404},
		"admin api":     {testMgmtToken, "/api/users/x/retire", 404},
		"api servers":   {testMgmtToken, "/api/servers", 404},
		"servers page":  {testMgmtToken, "/servers", 404},
		"unauth ui":     {"", "/", 404},
		"unknown":       {testMgmtToken, "/manage/v1/nothing", 404},
		"people no id":  {testMgmtToken, "/manage/v1/people/x", 404},
		"people extras": {testMgmtToken, "/manage/v1/people/x/retire/y", 404},
	} {
		if w := mgmtDo(h, tc.token, "GET", tc.path, ""); w.Code != tc.want {
			t.Errorf("%s: %d want %d", name, w.Code, tc.want)
		}
	}
	// The same token is not accepted as a different scheme.
	r := httptest.NewRequest("GET", "/manage/v1/people", nil)
	r.Header.Set("Authorization", "Basic "+testMgmtToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("basic scheme: %d", w.Code)
	}
}

func TestManagementPeopleLifecycle(t *testing.T) {
	_, h, us := mgmtFixture(t)
	alice, _ := us.Create("alice", "pw", "user")
	_, _ = us.Create("root", "pw", "admin")
	base := "/manage/v1/people/" + alice.ID
	do := func(method, path, body string) *httptest.ResponseRecorder {
		return mgmtDo(h, testMgmtToken, method, path, body)
	}
	list := func() store.Person {
		w := do("GET", "/manage/v1/people", "")
		var out struct {
			People []store.Person `json:"people"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.People) != 1 {
			t.Fatalf("people: %s", w.Body.String())
		}
		return out.People[0]
	}
	if p := list(); p.Retired || p.Email != "" || p.LastSeenAt != nil || len(p.Identities) != 0 {
		t.Fatalf("fresh: %+v", p)
	}
	link := `{"subject":"sub-a","email":"Alice@andersontechsolutions.com"}`
	if w := do("POST", base+"/identities", link); w.Code != 204 {
		t.Fatalf("link: %d", w.Code)
	}
	if w := do("POST", "/manage/v1/people/nope/identities", link); w.Code != 404 {
		t.Fatalf("link unknown: %d", w.Code)
	}
	if p := list(); p.Email != "alice@andersontechsolutions.com" || p.Retired || len(p.Identities) != 1 {
		t.Fatalf("linked: %+v", p)
	}

	// Last seen is recorded and surfaced.
	if err := us.TouchLastSeen(alice.ID); err != nil {
		t.Fatal(err)
	}
	if p := list(); p.LastSeenAt == nil {
		t.Fatal("last_seen_at missing")
	}

	// Retire disables; sessions and tokens are revoked.
	if w := do("POST", base+"/retire", ""); w.Code != 204 {
		t.Fatalf("retire: %d", w.Code)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-a", "alice@andersontechsolutions.com"); u != nil {
		t.Fatal("retired identity still resolves")
	}
	if p := list(); !p.Retired || p.Identities[0].DisabledAt == nil {
		t.Fatalf("retired: %+v", p)
	}
	// Un-retire reverses the identity change.
	if w := do("POST", base+"/unretire", ""); w.Code != 204 {
		t.Fatalf("unretire: %d", w.Code)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-a", "alice@andersontechsolutions.com"); u == nil || u.ID != alice.ID {
		t.Fatal("unretired identity does not resolve")
	}
	if p := list(); p.Retired || p.Identities[0].DisabledAt != nil {
		t.Fatalf("unretired: %+v", p)
	}
	// Repeats are safe.
	for _, a := range []string{"/unretire", "/retire", "/retire", "/unretire"} {
		if w := do("POST", base+a, ""); w.Code != 204 {
			t.Fatalf("repeat %s: %d", a, w.Code)
		}
	}
	for _, a := range []string{"/retire", "/unretire"} {
		if w := do("POST", "/manage/v1/people/nope"+a, ""); w.Code != 404 {
			t.Fatalf("unknown user %s: %d", a, w.Code)
		}
		if w := do("GET", base+a, ""); w.Code != 405 {
			t.Fatalf("method %s: %d", a, w.Code)
		}
	}
	// Unlink.
	if w := do("DELETE", base+"/identities", `{"subject":"sub-a"}`); w.Code != 204 {
		t.Fatalf("unlink: %d", w.Code)
	}
	if w := do("DELETE", base+"/identities", `{"subject":"sub-a"}`); w.Code != 404 {
		t.Fatalf("unlink twice: %d", w.Code)
	}
	if p := list(); len(p.Identities) != 0 || p.Retired {
		t.Fatalf("unlinked: %+v", p)
	}
}

func TestManagementAdminsNeverListedOrChanged(t *testing.T) {
	_, h, us := mgmtFixture(t)
	root, _ := us.Create("root", "pw", "admin")
	for _, a := range []string{"/retire", "/unretire"} {
		if w := mgmtDo(h, testMgmtToken, "POST", "/manage/v1/people/"+root.ID+a, ""); w.Code != 404 {
			t.Errorf("admin %s: %d", a, w.Code)
		}
	}
	if w := mgmtDo(h, testMgmtToken, "PUT", "/manage/v1/people/"+root.ID+"/profile", `{"profile_id":null}`); w.Code != 404 {
		t.Errorf("admin profile: %d", w.Code)
	}
	w := mgmtDo(h, testMgmtToken, "GET", "/manage/v1/people", "")
	if strings.Contains(w.Body.String(), "root") || !strings.Contains(w.Body.String(), `"people":[]`) {
		t.Errorf("list: %s", w.Body.String())
	}
}

func TestManagementUnretireKeepsRevocation(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	u, _ := us.Create("bob", "pw", "user")
	if err := us.LinkIdentity(u.ID, "keycloak", "sub-b", "bob@andersontechsolutions.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO oauth_tokens(token_hash,user_id,client_id,scope,resource,expires_at) VALUES('h',?,'c','','',datetime('now','+1 day'))", u.ID); err != nil {
		t.Fatal(err)
	}
	if err := us.RetireIdentityUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if err := us.UnretireIdentityUser(u.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM oauth_tokens WHERE user_id=?", u.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tokens after unretire: %d %v", n, err)
	}
	if got, _ := us.ResolveIdentity("keycloak", "sub-b", "bob@andersontechsolutions.com"); got == nil {
		t.Fatal("identity not re-enabled")
	}
}

func TestManagementSetProfile(t *testing.T) {
	s, h, us := mgmtFixture(t)
	alice, _ := us.Create("alice", "pw", "user")
	prof, err := s.profileStore.Create("Warehouse", "")
	if err != nil {
		t.Fatal(err)
	}
	path := "/manage/v1/people/" + alice.ID + "/profile"
	if w := mgmtDo(h, testMgmtToken, "PUT", path, `{"profile_id":"`+prof.ID+`"}`); w.Code != 204 {
		t.Fatalf("set: %d", w.Code)
	}
	people, _ := us.ListPeople()
	if people[0].ProfileID == nil || *people[0].ProfileID != prof.ID || people[0].ProfileName != "Warehouse" {
		t.Fatalf("profile: %+v", people[0])
	}
	for name, tc := range map[string]struct {
		path, body string
		want       int
	}{
		"unknown profile": {path, `{"profile_id":"nope"}`, 400},
		"unknown user":    {"/manage/v1/people/nope/profile", `{"profile_id":null}`, 404},
		"bad json":        {path, `{`, 400},
		"unknown field":   {path, `{"profile_id":null,"x":1}`, 400},
		"clear":           {path, `{"profile_id":null}`, 204},
	} {
		if w := mgmtDo(h, testMgmtToken, "PUT", tc.path, tc.body); w.Code != tc.want {
			t.Errorf("%s: %d want %d", name, w.Code, tc.want)
		}
	}
	people, _ = us.ListPeople()
	if people[0].ProfileID != nil {
		t.Fatalf("not cleared: %+v", people[0])
	}
	if w := mgmtDo(h, testMgmtToken, "GET", path, ""); w.Code != 405 {
		t.Fatalf("method: %d", w.Code)
	}
	w := mgmtDo(h, testMgmtToken, "GET", "/manage/v1/profiles", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"Warehouse"`) {
		t.Fatalf("profiles: %d %s", w.Code, w.Body.String())
	}
}

func TestTouchLastSeenThrottled(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	u, _ := us.Create("carol", "pw", "user")
	if err := us.TouchLastSeen(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET last_seen_at=datetime('now','-10 seconds') WHERE id=?", u.ID); err != nil {
		t.Fatal(err)
	}
	_ = us.TouchLastSeen(u.ID)
	var stale int
	_ = db.QueryRow("SELECT count(*) FROM users WHERE id=? AND last_seen_at < datetime('now','-5 seconds')", u.ID).Scan(&stale)
	if stale != 1 {
		t.Fatal("touch within a minute should not rewrite")
	}
	if _, err := db.Exec("UPDATE users SET last_seen_at=datetime('now','-2 minutes') WHERE id=?", u.ID); err != nil {
		t.Fatal(err)
	}
	_ = us.TouchLastSeen(u.ID)
	_ = db.QueryRow("SELECT count(*) FROM users WHERE id=? AND last_seen_at < datetime('now','-5 seconds')", u.ID).Scan(&stale)
	if stale != 0 {
		t.Fatal("touch after a minute should rewrite")
	}
}

func TestMCPAuthRecordsLastSeen(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	u, _ := us.Create("dave", "pw", "user")
	key, _, err := us.CreateAPIKey(u.ID, "k", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := MCPAuth(us, store.NewOAuthTokenStore(db), "https://x")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	r := httptest.NewRequest("POST", "/mcp/x", nil)
	r.Header.Set("Authorization", "Bearer bad")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if p, _ := us.ListPeople(); p[0].LastSeenAt != nil {
		t.Fatal("failed auth recorded as seen")
	}
	r = httptest.NewRequest("POST", "/mcp/x", nil)
	r.Header.Set("Authorization", "Bearer "+key)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if p, _ := us.ListPeople(); p[0].LastSeenAt == nil {
		t.Fatal("authenticated call not recorded")
	}
}

func TestDisableBlocksEveryCredentialAndEnableRestores(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	s := &Server{users: us, profileStore: store.NewProfileStore(db), cfg: &config.Config{}}
	h := s.managementHandler(testMgmtToken)
	oauthTokens := store.NewOAuthTokenStore(db)

	// A person with an identity, an API key and an OAuth token, plus a bot
	// (key only, no identity).
	alice, _ := us.Create("alice", "pw", "user")
	bot, _ := us.Create("bot", "pw", "user")
	if err := us.LinkIdentity(alice.ID, "keycloak", "sub-a", "alice@andersontechsolutions.com"); err != nil {
		t.Fatal(err)
	}
	aliceKey, _, err := us.CreateAPIKey(alice.ID, "k", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	botKey, _, err := us.CreateAPIKey(bot.ID, "k", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := oauthTokens.Create("hash-a", alice.ID, "c", "", "", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	status := func(key string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/mcp/x", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		MCPAuth(us, oauthTokens, "https://x")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })).ServeHTTP(w, r)
		return w.Code
	}
	if status(aliceKey) != 200 || status(botKey) != 200 {
		t.Fatal("keys should work before disable")
	}
	for _, id := range []string{alice.ID, bot.ID} {
		if w := mgmtDo(h, testMgmtToken, "POST", "/manage/v1/people/"+id+"/retire", ""); w.Code != 204 {
			t.Fatalf("retire: %d", w.Code)
		}
	}
	if status(aliceKey) != 401 || status(botKey) != 401 {
		t.Fatal("API keys must stop working after disable")
	}
	if u, _ := oauthTokens.Validate("anything"); u != nil {
		t.Fatal("unexpected user")
	}
	// A token minted before the disable (inserted after the revoke) is refused too.
	raw := "late-token"
	sum := sha256.Sum256([]byte(raw))
	if err := oauthTokens.Create(hex.EncodeToString(sum[:]), alice.ID, "c", "", "", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if status(raw) != 401 {
		t.Fatal("OAuth token must be refused for a disabled user")
	}
	// The list shows both as retired, and tells the bot from a person.
	var out struct {
		People []store.Person `json:"people"`
	}
	_ = json.Unmarshal(mgmtDo(h, testMgmtToken, "GET", "/manage/v1/people", "").Body.Bytes(), &out)
	for _, p := range out.People {
		if !p.Retired || !p.HasAPIKey {
			t.Errorf("%s: retired=%v has_api_key=%v", p.Username, p.Retired, p.HasAPIKey)
		}
		if p.Username == "bot" && len(p.Identities) != 0 {
			t.Error("bot should have no identity")
		}
	}
	// Keys were blocked, not deleted: enabling restores them.
	for _, id := range []string{alice.ID, bot.ID} {
		if w := mgmtDo(h, testMgmtToken, "POST", "/manage/v1/people/"+id+"/unretire", ""); w.Code != 204 {
			t.Fatalf("unretire: %d", w.Code)
		}
	}
	if status(aliceKey) != 200 || status(botKey) != 200 {
		t.Fatal("API keys must work again after enable")
	}
	_ = json.Unmarshal(mgmtDo(h, testMgmtToken, "GET", "/manage/v1/people", "").Body.Bytes(), &out)
	for _, p := range out.People {
		if p.Retired {
			t.Errorf("%s still retired", p.Username)
		}
	}
}
