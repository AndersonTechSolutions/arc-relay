package server

import (
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmployeeRetirement(t *testing.T) {
	db := testutil.OpenTestDB(t)
	_, err := db.Exec(`INSERT INTO servers(id,name,display_name,server_type) VALUES('s','pilot','Pilot','http');
 INSERT INTO agent_profiles(id,name) VALUES('p','private');
 INSERT INTO users(id,username,role,password_hash,default_profile_id) VALUES('u','pilot','user','!','p');
 INSERT INTO sessions(id,user_id,expires_at) VALUES('sid','u',CURRENT_TIMESTAMP);
 INSERT INTO oauth_tokens(token_hash,user_id,client_id,expires_at) VALUES('hash','u','c',CURRENT_TIMESTAMP);
 INSERT INTO profile_permissions VALUES('p','s','tool','lookup');
 INSERT INTO api_keys(id,user_id,key_hash,name) VALUES('k','u','a','test');
 INSERT INTO invite_tokens(id,token_hash,redeemed_user_id,created_by,expires_at) VALUES('i','b','u','u',CURRENT_TIMESTAMP);`)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{users: store.NewUserStore(db)}
	token := strings.Repeat("x", 32)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	public, revoke := s.employeeGate(next, "u", "pilot", token)
	for _, tc := range []struct {
		uid, token string
		want       int
	}{{"wrong", token, 404}, {"u", "", 404}, {"u", token, 204}, {"u", token, 204}} {
		r := httptest.NewRequest("POST", "/revoke", strings.NewReader(`{"registration":"pilot","relay_id":"`+tc.uid+`"}`))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Idempotency-Key", strings.Repeat("a", 64))
		w := httptest.NewRecorder()
		revoke.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
		w = httptest.NewRecorder()
		public.ServeHTTP(w, r)
		if (w.Code == 404) != (tc.want == 204) {
			t.Fatal("public gate")
		}
	}
	restarted, _ := s.employeeGate(next, "u", "pilot", token)
	w := httptest.NewRecorder()
	restarted.ServeHTTP(w, httptest.NewRequest("GET", "/login", nil))
	if w.Code != 404 {
		t.Fatal("restart restored retired user")
	}
	for _, table := range []string{"api_keys", "sessions", "oauth_tokens", "invite_tokens", "profile_permissions"} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
}

func TestRetirementRejectsOtherTokenPaths(t *testing.T) {
	t.Setenv("ARC_RELAY_EMPLOYEE_ID", "test")
	t.Setenv("ARC_RELAY_EMPLOYEE_REVOKE_TOKEN_FILE", "/tmp/other-token")
	err := (&Server{}).configureRetirement(&http.Server{}, "pilot")
	if err == nil || err.Error() != "unexpected employee retirement token path" {
		t.Fatalf("expected path rejection before reading a file, got %v", err)
	}
}
