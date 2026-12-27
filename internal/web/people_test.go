package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/comma-compliance/arc-relay/internal/config"
)

const peopleToken = "0123456789abcdef0123456789abcdef-token"

type fakeRelay struct {
	mu    sync.Mutex
	calls []string
	auth  []string
}

func (f *fakeRelay) calledWith() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func peopleRig(t *testing.T) (*dashRig, *fakeRelay, string) {
	t.Helper()
	rig := newDashRig(t)
	fr := &fakeRelay{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fr.mu.Lock()
		fr.auth = append(fr.auth, r.Header.Get("Authorization"))
		if r.Method != "GET" {
			fr.calls = append(fr.calls, r.Method+" "+r.URL.Path)
		}
		fr.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+peopleToken {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/manage/v1/people" && r.Method == "GET":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"people":[
{"user_id":"u-active","username":"diego","email":"diego@andersontechsolutions.com","profile_name":"Warehouse","retired":false,"last_seen_at":"` + time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339) + `","identities":[{"subject":"s1"}]},
{"user_id":"u-off","username":"jsmith","email":"jsmith@andersontechsolutions.com","profile_name":"","retired":true,"last_seen_at":null,"identities":[{"subject":"s2"}]},
{"user_id":"u-new","username":"newbie","email":"","profile_name":"","retired":false,"has_api_key":false,"last_seen_at":null,"identities":[]},
{"user_id":"u-bot","username":"labelbot","email":"","profile_name":"Bots","retired":false,"has_api_key":true,"last_seen_at":null,"identities":[]},
{"user_id":"u-botoff","username":"oldbot","email":"","profile_name":"","retired":true,"has_api_key":true,"last_seen_at":null,"identities":[]}]}`))
		case strings.HasSuffix(r.URL.Path, "/retire") || strings.HasSuffix(r.URL.Path, "/unretire"):
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	tok := filepath.Join(t.TempDir(), "prod.token")
	if err := os.WriteFile(tok, []byte(peopleToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rig.h.cfg.EmployeeRelays = []config.EmployeeRelayConfig{{Name: "prod", BaseURL: srv.URL, TokenFile: tok}}
	rig.h.tmpls["people.html"] = template.Must(template.New("").Funcs(template.FuncMap{
		"deref": func(s *string) string { return "" }, "timeAgo": timeAgoStr,
	}).ParseFS(templateFS, "templates/layout.html", "templates/people.html"))
	return rig, fr, tok
}

func TestPeoplePageListsPeople(t *testing.T) {
	rig, fr, _ := peopleRig(t)
	w := httptest.NewRecorder()
	rig.h.handlePeople(w, rig.adminReq(t, "GET", "/people", nil))
	body := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, want := range []string{"diego@andersontechsolutions.com", "2h ago", "Warehouse", "Active",
		"jsmith@andersontechsolutions.com", "Off", "never", "Not linked",
		"/people/prod/u-active/disable", "/people/prod/u-off/enable",
		"labelbot", "Bot (key)", "/people/prod/u-bot/disable", "/people/prod/u-botoff/enable"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "/people/prod/u-new/") {
		t.Error("unlinked person offered an action")
	}
	if strings.Contains(body, peopleToken) || strings.Contains(body, "127.0.0.1") {
		t.Error("page leaks management token or URL")
	}
	if strings.Count(body, "Not linked") != 1 {
		t.Errorf("only the account with neither identity nor key is Not linked; got %d", strings.Count(body, "Not linked"))
	}
	if len(fr.calledWith()) != 0 {
		t.Errorf("GET changed something: %v", fr.calledWith())
	}
}

func TestPeoplePageAdminOnly(t *testing.T) {
	rig, fr, _ := peopleRig(t)
	plain, _ := rig.users.Create("plain", "pw", "user")
	w := httptest.NewRecorder()
	rig.h.handlePeople(w, rig.userReq(t, plain, "GET", "/people", nil))
	if w.Code != 403 {
		t.Fatalf("list: %d", w.Code)
	}
	w = httptest.NewRecorder()
	rig.h.handlePersonToggle(w, rig.userReq(t, plain, "POST", "/people/prod/u-active/disable", url.Values{}))
	if w.Code != 403 {
		t.Fatalf("toggle: %d", w.Code)
	}
	if len(fr.calledWith()) != 0 {
		t.Fatalf("non-admin reached relay: %v", fr.calledWith())
	}
}

func TestPeopleToggleCallsRelayAndAudits(t *testing.T) {
	rig, fr, _ := peopleRig(t)
	var logs strings.Builder
	prev := slogSwap(&logs)
	defer prev()
	for path, want := range map[string]string{
		"/people/prod/u-active/disable": "POST /manage/v1/people/u-active/retire",
		"/people/prod/u-off/enable":     "POST /manage/v1/people/u-off/unretire",
	} {
		w := httptest.NewRecorder()
		rig.h.handlePersonToggle(w, rig.adminReq(t, "POST", path, url.Values{}))
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/people?relay=prod&done=") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Header().Get("Location"))
		}
		got := fr.calledWith()
		if got[len(got)-1] != want {
			t.Fatalf("%s: relay got %v want %s", path, got, want)
		}
	}
	out := logs.String()
	for _, want := range []string{"people audit", "actor=dash-admin", "relay=prod", "person_id=u-active",
		"person=diego", "action=disable", "action=enable", "result=ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("audit log missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, peopleToken) {
		t.Error("audit log leaks token")
	}
}

func TestPeopleToggleRejections(t *testing.T) {
	rig, fr, tok := peopleRig(t)
	for name, tc := range map[string]struct {
		method, path string
		want         int
	}{
		"unknown relay":  {"POST", "/people/nope/u-active/disable", 404},
		"bad id":         {"POST", "/people/prod/..%2Fx/disable", 404},
		"bad action":     {"POST", "/people/prod/u-active/delete", 404},
		"extra segments": {"POST", "/people/prod/u-active/disable/x", 404},
		"GET":            {"GET", "/people/prod/u-active/disable", 405},
	} {
		w := httptest.NewRecorder()
		var form url.Values
		if tc.method == "POST" {
			form = url.Values{}
		}
		rig.h.handlePersonToggle(w, rig.adminReq(t, tc.method, tc.path, form))
		if w.Code != tc.want {
			t.Errorf("%s: %d want %d", name, w.Code, tc.want)
		}
	}
	// Unknown person id: audit says failed, nothing changed on the relay.
	w := httptest.NewRecorder()
	rig.h.handlePersonToggle(w, rig.adminReq(t, "POST", "/people/prod/u-missing/disable", url.Values{}))
	if !strings.HasSuffix(w.Header().Get("Location"), "done=failed") || len(fr.calledWith()) != 0 {
		t.Errorf("unknown person: %s %v", w.Header().Get("Location"), fr.calledWith())
	}
	// Bad token: the relay answers 401, the change is reported as failed.
	if err := os.WriteFile(tok, []byte("wrong-token-wrong-token-wrong-token-xx"), 0o600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	rig.h.handlePersonToggle(w, rig.adminReq(t, "POST", "/people/prod/u-active/disable", url.Values{}))
	if !strings.HasSuffix(w.Header().Get("Location"), "done=failed") {
		t.Errorf("bad token: %s", w.Header().Get("Location"))
	}
}

// CSRF is enforced by requireAuth for every POST, including the new routes.
func TestPeopleToggleRequiresCSRF(t *testing.T) {
	rig, fr, _ := peopleRig(t)
	sid := "sess-csrf"
	if err := rig.h.sessionStore.Create(sid, rig.admin.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("session: %v", err)
	}
	h := rig.h.requireAuth(rig.h.handlePersonToggle)
	req := httptest.NewRequest("POST", "/people/prod/u-active/disable", strings.NewReader(""))
	req.AddCookie(&http.Cookie{Name: "session", Value: sid})
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != 403 || len(fr.calledWith()) != 0 {
		t.Fatalf("no token: %d %v", w.Code, fr.calledWith())
	}
	form := url.Values{"csrf_token": {rig.h.csrfToken(sid)}}
	req = httptest.NewRequest("POST", "/people/prod/u-active/disable", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "session", Value: sid})
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusSeeOther || len(fr.calledWith()) != 1 {
		t.Fatalf("valid token: %d %v", w.Code, fr.calledWith())
	}
}

func TestPeoplePageErrorsAreContained(t *testing.T) {
	rig, _, tok := peopleRig(t)
	rig.h.cfg.EmployeeRelays[0].BaseURL = "http://127.0.0.1:1"
	w := httptest.NewRecorder()
	rig.h.handlePeople(w, rig.adminReq(t, "GET", "/people", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Could not load people") {
		t.Fatalf("unreachable: %d", w.Code)
	}
	_ = os.Remove(tok)
	w = httptest.NewRecorder()
	rig.h.handlePeople(w, rig.adminReq(t, "GET", "/people", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Could not load people") {
		t.Fatalf("missing token: %d", w.Code)
	}
	rig.h.cfg.EmployeeRelays = nil
	w = httptest.NewRecorder()
	rig.h.handlePeople(w, rig.adminReq(t, "GET", "/people", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "No employee Relays are configured") {
		t.Fatalf("none configured: %d", w.Code)
	}
}

func TestPeopleFailedMessageIsHonest(t *testing.T) {
	rig, _, _ := peopleRig(t)
	w := httptest.NewRecorder()
	rig.h.handlePeople(w, rig.adminReq(t, "GET", "/people?relay=prod&done=failed", nil))
	body := w.Body.String()
	if !strings.Contains(body, "could not be confirmed. Reload to see the current state.") || strings.Contains(body, "Nothing was changed") {
		t.Errorf("flash: %s", body)
	}
}
