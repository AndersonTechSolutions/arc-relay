package web

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/comma-compliance/arc-relay/internal/store"
)

const employeeIssuer = "https://login.andersontechsolutions.com/realms/andersontech"
const employeeProtocol = employeeIssuer + "/protocol/openid-connect"
const employeeClient = "employee-mcp"
const flowCookie = "__Host-employee-flow"

type employeeFlow struct {
	browser, nonce, verifier, next string
	expires                        time.Time
}
type employeeFlows struct {
	sync.Mutex
	pending map[string]employeeFlow
}

func (f *employeeFlows) start(next string) (string, employeeFlow) {
	f.Lock()
	defer f.Unlock()
	if f.pending == nil {
		f.pending = make(map[string]employeeFlow)
	}
	now := time.Now()
	for k, v := range f.pending {
		if !now.Before(v.expires) {
			delete(f.pending, k)
		}
	}
	if len(f.pending) >= 256 {
		return "", employeeFlow{}
	}
	state := rand.Text()
	v := employeeFlow{rand.Text(), rand.Text(), oauth2.GenerateVerifier(), next, now.Add(5 * time.Minute)}
	f.pending[state] = v
	return state, v
}
func (f *employeeFlows) take(state, browser string) (employeeFlow, bool) {
	f.Lock()
	defer f.Unlock()
	v, ok := f.pending[state]
	if !ok || v.browser != browser || !time.Now().Before(v.expires) {
		return employeeFlow{}, false
	}
	delete(f.pending, state)
	return v, true
}

type employeeClaims struct {
	Email    string `json:"email"`
	Verified bool   `json:"email_verified"`
}

// employeeMulti reports whether one relay serves many employees, each linked
// through the user_identities table instead of a fixed subject and email.
func employeeMulti() bool {
	return os.Getenv("ARC_RELAY_EMPLOYEE_MODE") == "multi" && os.Getenv("ARC_RELAY_EMPLOYEE_AUTH") == "keycloak"
}

// verifiedEmployee checks the claims every mode needs: a subject, the flow's
// nonce and a verified company email.
func verifiedEmployee(id *oidc.IDToken, claims employeeClaims, flow employeeFlow) bool {
	email := strings.ToLower(claims.Email)
	return id.Subject != "" && id.Nonce != "" && id.Nonce == flow.nonce && claims.Verified &&
		strings.HasSuffix(email, "@andersontechsolutions.com")
}

func matchesEmployee(id *oidc.IDToken, claims employeeClaims, flow employeeFlow) bool {
	return verifiedEmployee(id, claims, flow) && id.Subject == os.Getenv("ARC_RELAY_EMPLOYEE_SUBJECT") &&
		strings.ToLower(claims.Email) == os.Getenv("ARC_RELAY_EMPLOYEE_EMAIL")
}

// resolveEmployee maps verified claims to the Relay user who may sign in, or nil.
func (h *Handlers) resolveEmployee(id *oidc.IDToken, claims employeeClaims, flow employeeFlow) *store.User {
	var u *store.User
	var err error
	if employeeMulti() {
		if !verifiedEmployee(id, claims, flow) {
			return nil
		}
		u, err = h.users.ResolveIdentity("keycloak", id.Subject, claims.Email)
		if err != nil || u == nil || u.Role != "user" || u.DefaultProfileID == nil {
			return nil
		}
		if off, err := h.users.IsDisabled(u.ID); err != nil || off {
			return nil
		}
		_ = h.users.TouchLastSeen(u.ID)
		return u
	}
	if !matchesEmployee(id, claims, flow) {
		return nil
	}
	u, err = h.users.Get(os.Getenv("ARC_RELAY_EMPLOYEE_ID"))
	if err != nil || u == nil || u.Role != "user" || u.Username != os.Getenv("ARC_RELAY_EMPLOYEE_USERNAME") || u.DefaultProfileID == nil {
		return nil
	}
	return u
}

func (h *Handlers) employeeSSO(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	deny := func() {
		http.Error(w, "Employee sign-in unavailable. Reconnect from your MCP client.", http.StatusForbidden)
	}
	if r.Method != "GET" || (!employeeMulti() && (os.Getenv("ARC_RELAY_EMPLOYEE_SUBJECT") == "" || os.Getenv("ARC_RELAY_EMPLOYEE_EMAIL") == "")) {
		deny()
		return
	}
	cfg := oauth2.Config{ClientID: employeeClient, RedirectURL: h.cfg.PublicBaseURL() + "/login",
		Endpoint: oauth2.Endpoint{AuthURL: employeeProtocol + "/auth", TokenURL: employeeProtocol + "/token", AuthStyle: oauth2.AuthStyleInParams},
		Scopes:   []string{"openid", "email"}}
	q := r.URL.Query()
	if !q.Has("state") && !q.Has("code") && !q.Has("error") {
		next := q.Get("next")
		if !strings.HasPrefix(next, "/authorize?") || strings.ContainsAny(next, "\r\n#") {
			deny()
			return
		}
		state, v := h.employeeFlows.start(next)
		if state == "" {
			deny()
			return
		}
		http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: v.browser, Path: "/", MaxAge: 300, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		// Only the encoded OAuth parameters vary. Keep the destination fixed.
		authURL, err := url.Parse(cfg.AuthCodeURL(state, oidc.Nonce(v.nonce), oauth2.S256ChallengeOption(v.verifier)))
		if err != nil || authURL.Query().Get("state") != state {
			deny()
			return
		}
		w.Header().Set("Location", employeeProtocol+"/auth?"+authURL.Query().Encode())
		w.WriteHeader(http.StatusFound)
		return
	}
	c, err := r.Cookie(flowCookie)
	if err != nil || q.Get("code") == "" || q.Has("error") {
		deny()
		return
	}
	flow, ok := h.employeeFlows.take(q.Get("state"), c.Value)
	if !ok {
		deny()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	token, err := cfg.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(flow.verifier))
	if err != nil {
		deny()
		return
	}
	raw, _ := token.Extra("id_token").(string)
	keys := oidc.NewRemoteKeySet(ctx, employeeProtocol+"/certs")
	verifier := oidc.NewVerifier(employeeIssuer, keys, &oidc.Config{ClientID: employeeClient})
	id, err := verifier.Verify(ctx, raw)
	var claims employeeClaims
	if err != nil || id.Claims(&claims) != nil {
		deny()
		return
	}
	u := h.resolveEmployee(id, claims, flow)
	if u == nil {
		deny()
		return
	}
	sid, err := generateID()
	if err != nil || h.sessionStore.Create(sid, u.ID, time.Now().Add(15*time.Minute)) != nil {
		deny()
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "session", Value: sid, Path: "/", MaxAge: 900, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, flow.next, http.StatusSeeOther)
}
