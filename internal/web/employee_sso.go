package web

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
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

// signInDenial is why an employee sign-in was refused: a short code for the log
// and a sentence for the person looking at the page.
type signInDenial struct{ code, text string }

var (
	denyRequest     = signInDenial{"bad_request", "This sign-in link isn't valid. Start the connection again from your MCP client."}
	denyBusy        = signInDenial{"too_many_pending", "Too many sign-ins are in progress. Wait a few minutes, then start again from your MCP client."}
	denyExpired     = signInDenial{"expired", "This sign-in expired or was already used. Start the connection again from your MCP client and finish within 5 minutes."}
	denyCancelled   = signInDenial{"provider_error", "The sign-in was cancelled or refused by the login page. Start the connection again from your MCP client."}
	denyExchange    = signInDenial{"token_exchange", "The connector couldn't confirm this sign-in with the login server. Try again in a minute; if it keeps failing, tell your administrator."}
	denyToken       = signInDenial{"invalid_token", "The connector couldn't confirm this sign-in with the login server. Try again in a minute; if it keeps failing, tell your administrator."}
	denyUnverified  = signInDenial{"email_not_verified", "This login's email address isn't verified. Ask your administrator to verify it."}
	denyDomain      = signInDenial{"not_company_email", "This login isn't a company account. Sign in with your company account."}
	denyNotLinked   = signInDenial{"not_linked", "This login isn't linked to a connector account. Ask your administrator to link it. Signing in again won't help."}
	denyEmailChange = signInDenial{"email_changed", "This login's email address no longer matches its connector account. Ask your administrator to link it again."}
	denyDisabled    = signInDenial{"disabled", "Connector access for this login is turned off. Ask your administrator."}
	denyNoProfile   = signInDenial{"no_profile", "This login's connector account isn't finished: it has no tools assigned. Ask your administrator."}
	denyAccount     = signInDenial{"account_not_allowed", "This login's connector account can't be used here. Ask your administrator."}
	denyInternal    = signInDenial{"internal", "The connector had a problem finishing this sign-in. Try again in a minute; if it keeps failing, tell your administrator."}
)

// resolveEmployee maps verified claims to the Relay user who may sign in, or
// says why not.
func (h *Handlers) resolveEmployee(id *oidc.IDToken, claims employeeClaims, flow employeeFlow) (*store.User, *signInDenial) {
	if id.Subject == "" || id.Nonce == "" || id.Nonce != flow.nonce {
		return nil, &denyToken
	}
	if !claims.Verified {
		return nil, &denyUnverified
	}
	if !verifiedEmployee(id, claims, flow) {
		return nil, &denyDomain
	}
	if employeeMulti() {
		u, err := h.users.ResolveIdentity("keycloak", id.Subject, claims.Email)
		if err != nil {
			return nil, &denyInternal
		}
		if u == nil {
			return nil, h.whyUnresolved(id.Subject)
		}
		if off, err := h.users.IsDisabled(u.ID); err != nil {
			return nil, &denyInternal
		} else if off {
			return nil, &denyDisabled
		}
		if u.Role != "user" {
			return nil, &denyAccount
		}
		if u.DefaultProfileID == nil {
			return nil, &denyNoProfile
		}
		_ = h.users.TouchLastSeen(u.ID)
		return u, nil
	}
	if !matchesEmployee(id, claims, flow) {
		return nil, &denyNotLinked
	}
	u, err := h.users.Get(os.Getenv("ARC_RELAY_EMPLOYEE_ID"))
	if err != nil {
		return nil, &denyInternal
	}
	if u == nil || u.Role != "user" || u.Username != os.Getenv("ARC_RELAY_EMPLOYEE_USERNAME") {
		return nil, &denyAccount
	}
	if u.DefaultProfileID == nil {
		return nil, &denyNoProfile
	}
	return u, nil
}

// whyUnresolved explains a login ResolveIdentity refused. It never grants access.
func (h *Handlers) whyUnresolved(subject string) *signInDenial {
	all, err := h.users.ListAllIdentities()
	if err != nil {
		return &denyInternal
	}
	for _, list := range all {
		for _, i := range list {
			if i.Provider == "keycloak" && i.Subject == subject {
				if i.DisabledAt != nil {
					return &denyDisabled
				}
				return &denyEmailChange
			}
		}
	}
	return &denyNotLinked
}

func (h *Handlers) employeeSSO(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	// who is filled in once the login server has confirmed the person.
	var who struct{ subject, email string }
	deny := func(d signInDenial, err error) {
		attrs := []any{"reason", d.code}
		text := d.text
		if who.subject != "" {
			attrs = append(attrs, "subject", who.subject, "email", who.email)
			text += "\n\nSigned in as: " + who.email
		}
		if err != nil {
			attrs = append(attrs, "err", err)
		}
		slog.Warn("employee sign-in denied", attrs...)
		http.Error(w, text, http.StatusForbidden)
	}
	if r.Method != "GET" || (!employeeMulti() && (os.Getenv("ARC_RELAY_EMPLOYEE_SUBJECT") == "" || os.Getenv("ARC_RELAY_EMPLOYEE_EMAIL") == "")) {
		deny(denyRequest, nil)
		return
	}
	cfg := oauth2.Config{ClientID: employeeClient, RedirectURL: h.cfg.PublicBaseURL() + "/login",
		Endpoint: oauth2.Endpoint{AuthURL: employeeProtocol + "/auth", TokenURL: employeeProtocol + "/token", AuthStyle: oauth2.AuthStyleInParams},
		Scopes:   []string{"openid", "email"}}
	q := r.URL.Query()
	if !q.Has("state") && !q.Has("code") && !q.Has("error") {
		next := q.Get("next")
		if !strings.HasPrefix(next, "/authorize?") || strings.ContainsAny(next, "\r\n#") {
			deny(denyRequest, nil)
			return
		}
		state, v := h.employeeFlows.start(next)
		if state == "" {
			deny(denyBusy, nil)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: v.browser, Path: "/", MaxAge: 300, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		// Only the encoded OAuth parameters vary. Keep the destination fixed.
		authURL, err := url.Parse(cfg.AuthCodeURL(state, oidc.Nonce(v.nonce), oauth2.S256ChallengeOption(v.verifier)))
		if err != nil || authURL.Query().Get("state") != state {
			deny(denyInternal, err)
			return
		}
		w.Header().Set("Location", employeeProtocol+"/auth?"+authURL.Query().Encode())
		w.WriteHeader(http.StatusFound)
		return
	}
	if q.Has("error") || q.Get("code") == "" {
		deny(denyCancelled, nil)
		return
	}
	c, err := r.Cookie(flowCookie)
	if err != nil {
		deny(denyExpired, nil)
		return
	}
	flow, ok := h.employeeFlows.take(q.Get("state"), c.Value)
	if !ok {
		deny(denyExpired, nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	token, err := cfg.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(flow.verifier))
	if err != nil {
		// The library error can quote the login server's reply, so log only its kind.
		deny(denyExchange, exchangeError(err))
		return
	}
	raw, _ := token.Extra("id_token").(string)
	keys := oidc.NewRemoteKeySet(ctx, employeeProtocol+"/certs")
	verifier := oidc.NewVerifier(employeeIssuer, keys, &oidc.Config{ClientID: employeeClient})
	id, err := verifier.Verify(ctx, raw)
	var claims employeeClaims
	if err == nil {
		err = id.Claims(&claims)
	}
	if err != nil {
		deny(denyToken, err)
		return
	}
	who.subject, who.email = id.Subject, claims.Email
	u, denial := h.resolveEmployee(id, claims, flow)
	if denial != nil {
		deny(*denial, nil)
		return
	}
	sid, err := generateID()
	if err == nil {
		err = h.sessionStore.Create(sid, u.ID, time.Now().Add(15*time.Minute))
	}
	if err != nil {
		deny(denyInternal, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "session", Value: sid, Path: "/", MaxAge: 900, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, flow.next, http.StatusSeeOther)
}

func exchangeError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		if re.ErrorCode != "" {
			return errors.New("login server refused the code: " + re.ErrorCode)
		}
		return errors.New("login server refused the code")
	}
	return errors.New("login server unreachable")
}
