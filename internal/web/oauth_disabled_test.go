package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/comma-compliance/arc-relay/internal/oauth"
	"github.com/comma-compliance/arc-relay/internal/store"
)

func oauthRig(t *testing.T) (*dashRig, *store.User) {
	rig := newDashRig(t)
	db := rig.testDB
	rig.h.oauthProv = newOAuthProvider(store.NewOAuthTokenStore(db), store.NewOAuthClientStore(db), store.NewOAuthRefreshTokenStore(db))
	if err := rig.h.oauthProv.clientStore.Create("cid", "", "c", "none", []string{"http://localhost/cb"}); err != nil {
		t.Fatal(err)
	}
	u, err := rig.users.Create("emp", "pw", "user")
	if err != nil {
		t.Fatal(err)
	}
	return rig, u
}

func tokenCall(rig *dashRig, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	rig.h.handleOAuthToken(w, r)
	return w
}

func TestOAuthExchangeRefusesDisabledUser(t *testing.T) {
	rig, u := oauthRig(t)
	if err := rig.users.LinkIdentity(u.ID, "keycloak", "s", "emp@andersontechsolutions.com"); err != nil {
		t.Fatal(err)
	}
	verifier := "verifier-verifier-verifier-verifier-1234"
	code := func() string {
		c, err := rig.h.oauthProv.codes.create("cid", u.ID, "http://localhost/cb", oauth.ComputeCodeChallenge(verifier), "", "")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	exchange := func(c string) int {
		return tokenCall(rig, url.Values{"grant_type": {"authorization_code"}, "code": {c}, "client_id": {"cid"},
			"redirect_uri": {"http://localhost/cb"}, "code_verifier": {verifier}}).Code
	}
	// A code issued before the disable cannot mint a token afterwards.
	pending := code()
	if err := rig.users.RetireIdentityUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if got := exchange(pending); got != http.StatusBadRequest {
		t.Fatalf("pending code after disable: %d", got)
	}
	// A refresh token that exists at disable time is refused too.
	if err := rig.h.oauthProv.refreshStore.Create(hashHex("refresh-1"), u.ID, "cid", "", "", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if w := tokenCall(rig, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"refresh-1"}, "client_id": {"cid"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("refresh after disable: %d", w.Code)
	}
	var n int
	_ = rig.testDB.QueryRow("SELECT count(*) FROM oauth_tokens WHERE user_id=?", u.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("tokens minted for disabled user: %d", n)
	}
	// After enabling, the exchange works again.
	if err := rig.users.UnretireIdentityUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if got := exchange(code()); got != http.StatusOK {
		t.Fatalf("code after enable: %d", got)
	}
}

func TestDisabledUserIdentityBlocked(t *testing.T) {
	rig, u := oauthRig(t)
	if err := rig.users.LinkIdentity(u.ID, "keycloak", "s", "emp@andersontechsolutions.com"); err != nil {
		t.Fatal(err)
	}
	prof, _ := store.NewProfileStore(rig.testDB).Create("p", "")
	if err := rig.users.SetPersonProfile(u.ID, &prof.ID); err != nil {
		t.Fatal(err)
	}
	if off, _ := rig.users.IsDisabled(u.ID); off {
		t.Fatal("fresh user disabled")
	}
	_ = rig.users.RetireIdentityUser(u.ID)
	if off, _ := rig.users.IsDisabled(u.ID); !off {
		t.Fatal("retired user not disabled")
	}
	if got, _ := rig.users.ResolveIdentity("keycloak", "s", "emp@andersontechsolutions.com"); got != nil {
		t.Fatal("identity resolves for disabled user")
	}
}

func hashHex(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}
