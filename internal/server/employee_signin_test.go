package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/config"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
	"github.com/comma-compliance/arc-relay/internal/web"
)

func TestEmployeeSignIn(t *testing.T) {
	const base = "https://mcp.example"
	const registration = "odoo-catalog-staging-user-pilot"
	const callback = "https://client.example/callback"
	db := testutil.OpenTestDB(t)
	users := store.NewUserStore(db)
	employee, err := users.Create("pilot", "local-only", "user")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.BaseURL = base
	tokens := store.NewOAuthTokenStore(db)
	mux := http.NewServeMux()
	web.NewHandlers(cfg, nil, users, nil, nil, nil, nil, nil, store.NewSessionStore(db), nil, nil, nil, nil, tokens, nil, nil, nil, nil, nil, nil, nil).RegisterRoutes(mux)
	h, err := employeeIngress(mux, base, registration)
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	send := func(method, path, body string, status int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if path == "/register" {
			r.Header.Set("Content-Type", "application/json")
		}
		for _, c := range jar.Cookies(r.URL) {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, expected %d", method, r.URL.Path, w.Code, status)
		}
		jar.SetCookies(r.URL, w.Result().Cookies())
		return w
	}
	fields := func(w *httptest.ResponseRecorder) url.Values {
		values := url.Values{}
		for _, m := range regexp.MustCompile(`type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(w.Body.String(), -1) {
			values.Set(m[1], html.UnescapeString(m[2]))
		}
		return values
	}
	reg := send("POST", "/register", `{"client_name":"pilot","redirect_uris":["https://client.example/callback"],"token_endpoint_auth_method":"none"}`, 201)
	var client struct {
		ID string `json:"client_id"`
	}
	if json.Unmarshal(reg.Body.Bytes(), &client) != nil || client.ID == "" {
		t.Fatal("client registration")
	}
	verifier := strings.Repeat("x", 48)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"client_id": {client.ID}, "redirect_uri": {callback}, "response_type": {"code"}, "state": {"local-state"}, "resource": {base + "/mcp/" + registration}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}}
	authorize := "/authorize?" + q.Encode()
	start := send("GET", authorize, "", 302)
	login := fields(send("GET", start.Header().Get("Location"), "", 200))
	if login.Get("next") != authorize {
		t.Fatal("login continuation")
	}
	login.Set("username", "pilot")
	login.Set("password", "local-only")
	signed := send("POST", "/login", login.Encode(), 302)
	if signed.Header().Get("Location") != authorize {
		t.Fatal("consent continuation")
	}
	form := fields(send("GET", authorize, "", 200))
	if form.Get("csrf_token") == "" {
		t.Fatal("missing consent form")
	}
	form.Set("action", "approve")
	approved := send("POST", "/oauth/authorize", form.Encode(), 200)
	match := regexp.MustCompile(`href="(https://client.example/callback[^"]+)"`).FindStringSubmatch(approved.Body.String())
	if len(match) != 2 {
		t.Fatal("callback missing")
	}
	redirect, err := url.Parse(html.UnescapeString(match[1]))
	if err != nil || redirect.Query().Get("state") != "local-state" {
		t.Fatal("callback state")
	}
	exchange := url.Values{"client_id": {client.ID}, "grant_type": {"authorization_code"}, "code": {redirect.Query().Get("code")}, "redirect_uri": {callback}, "code_verifier": {verifier}}
	for i := 0; i < 2; i++ {
		result := send("POST", "/token", exchange.Encode(), 200)
		var pair struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
		}
		if json.Unmarshal(result.Body.Bytes(), &pair) != nil || pair.Refresh == "" {
			t.Fatal("token pair")
		}
		actor, err := tokens.Validate(pair.Access)
		if err != nil || actor == nil || actor.ID != employee.ID {
			t.Fatal("employee identity")
		}
		exchange = url.Values{"grant_type": {"refresh_token"}, "refresh_token": {pair.Refresh}, "client_id": {client.ID}}
	}
}
