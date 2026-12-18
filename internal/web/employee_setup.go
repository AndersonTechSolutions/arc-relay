package web

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func (h *Handlers) employeeSetup(w http.ResponseWriter, r *http.Request, registration string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == "GET" {
		_, _ = fmt.Fprint(w, `<!doctype html><meta name="viewport" content="width=device-width"><title>Employee catalog setup</title>
 <style>body{font:17px system-ui;max-width:30rem;margin:10vh auto;padding:1rem;color:#17334a}label,input,button{display:block;margin:.6rem 0}input,button{font:inherit;padding:.7rem}button{background:#155877;color:white;border:0;border-radius:.4rem}</style>
 <h1>Employee catalog setup</h1><p>Choose a new Relay password. Use 12 or more characters and keep it separate from your Odoo password.</p>
 <form method="post" action="/login?setup=1"><input type="hidden" name="invitation" id="invitation">
 <label>New password<input type="password" name="password" autocomplete="new-password" minlength="12" maxlength="72" required></label>
 <label>Confirm password<input type="password" name="confirm" autocomplete="new-password" required></label>
 <button>Activate account</button></form>
 <script>document.getElementById('invitation').value=location.hash.slice(1);history.replaceState(null,'','/login?setup=1')</script>`)
		return
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	pass := r.PostForm.Get("password")
	if len(pass) < 12 || len(pass) > 72 || pass != r.PostForm.Get("confirm") {
		http.Error(w, "Passwords must match and contain 12 to 72 bytes. Reopen the email link to retry.", 400)
		return
	}
	username := os.Getenv("ARC_RELAY_EMPLOYEE_USERNAME")
	uid := os.Getenv("ARC_RELAY_EMPLOYEE_ID")
	public, err := base64.StdEncoding.DecodeString(os.Getenv("ARC_RELAY_EMPLOYEE_PUBLIC_KEY"))
	exp, raw, _ := strings.Cut(r.PostForm.Get("invitation"), ".")
	sig, sigErr := base64.RawURLEncoding.DecodeString(raw)
	until, expErr := strconv.ParseInt(exp, 10, 64)
	now := time.Now().Unix()
	message := strings.Join([]string{"employee-setup-v1", registration, username, uid, exp}, "|")
	if err != nil || len(public) != ed25519.PublicKeySize || sigErr != nil || expErr != nil || until <= now || until > now+86460 || uid == "" || username == "" || !ed25519.Verify(public, []byte(message), sig) || !h.users.ActivateEmployee(uid, pass) {
		http.Error(w, "Invitation unavailable, expired or already used. Contact IT if you need help.", http.StatusForbidden)
		return
	}
	_, _ = fmt.Fprint(w, "<h1>Account activated</h1><p>Return to your email and add the connector in Claude or Codex. Sign in when prompted.</p>")
}
