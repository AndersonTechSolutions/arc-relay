package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/comma-compliance/arc-relay/internal/config"
)

// The People page lists the people of each configured employee Relay and lets
// an admin disable or re-enable one. It talks to the employee Relay's private
// management listener (see internal/server/management.go) from the server
// side; the browser never sees the URL or token.

var personID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// relayClient calls one employee Relay's management API.
type relayClient struct {
	cfg  config.EmployeeRelayConfig
	http *http.Client
}

func newRelayClient(cfg config.EmployeeRelayConfig) *relayClient {
	return &relayClient{cfg: cfg, http: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *relayClient) do(ctx context.Context, method, path string, out any) error {
	b, err := os.ReadFile(c.cfg.TokenFile)
	if err != nil {
		return errors.New("management token unreadable")
	}
	token := strings.TrimSpace(string(b))
	if len(token) < 32 {
		return errors.New("management token too short")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("employee Relay unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNoContent && out == nil {
		return nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("employee Relay answered %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// relayPerson is the subset of GET /manage/v1/people this page uses (the shape
// is defined by the employee Relay's management API).
type relayPerson struct {
	UserID      string     `json:"user_id"`
	Username    string     `json:"username"`
	Email       string     `json:"email"`
	ProfileName string     `json:"profile_name"`
	Retired     bool       `json:"retired"`
	HasAPIKey   bool       `json:"has_api_key"`
	LastSeenAt  *time.Time `json:"last_seen_at"`
	Identities  []struct {
		Subject string `json:"subject"`
	} `json:"identities"`
}

type peopleList struct {
	People []relayPerson `json:"people"`
}

func (c *relayClient) People(ctx context.Context) ([]relayPerson, error) {
	var out peopleList
	if err := c.do(ctx, http.MethodGet, "/manage/v1/people", &out); err != nil {
		return nil, err
	}
	return out.People, nil
}

func (c *relayClient) SetEnabled(ctx context.Context, id string, enabled bool) error {
	action := "retire"
	if enabled {
		action = "unretire"
	}
	return c.do(ctx, http.MethodPost, "/manage/v1/people/"+url.PathEscape(id)+"/"+action, nil)
}

func (h *Handlers) relayByName(name string) (config.EmployeeRelayConfig, bool) {
	for _, r := range h.cfg.EmployeeRelays {
		if r.Name == name {
			return r, true
		}
	}
	return config.EmployeeRelayConfig{}, false
}

// personView is a person row prepared for the template.
type personView struct {
	ID       string
	Name     string
	Email    string
	Profile  string
	Enabled  bool
	Bot      bool // no identity but an API key (a bot account)
	NoLogin  bool // neither identity nor key: cannot connect at all
	LastSeen string
}

var peopleFlash = map[string]string{
	"enabled":  "Access enabled.",
	"disabled": "Access disabled. Their sessions and tokens were revoked.",
	"failed":   "The change could not be confirmed. Reload to see the current state.",
}

func (h *Handlers) handlePeople(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data := map[string]any{"Nav": "people", "User": getUser(r), "Relays": h.cfg.EmployeeRelays}
	if len(h.cfg.EmployeeRelays) == 0 {
		h.render(w, r, "people.html", data)
		return
	}
	sel, ok := h.relayByName(r.URL.Query().Get("relay"))
	if !ok {
		sel = h.cfg.EmployeeRelays[0]
	}
	data["Selected"] = sel.Name
	if m, ok := peopleFlash[r.URL.Query().Get("done")]; ok {
		typ := "success"
		if r.URL.Query().Get("done") == "failed" {
			typ = "danger"
		}
		data["Flash"] = &Flash{Type: typ, Message: m}
	}
	people, err := newRelayClient(sel).People(r.Context())
	if err != nil {
		data["Error"] = true
		data["Flash"] = &Flash{Type: "danger", Message: fmt.Sprintf("Could not load people from %q: %v.", sel.Name, err)}
		h.render(w, r, "people.html", data)
		return
	}
	views := make([]personView, 0, len(people))
	for _, p := range people {
		bot := len(p.Identities) == 0 && p.HasAPIKey
		v := personView{ID: p.UserID, Name: p.Username, Email: p.Email, Profile: p.ProfileName,
			Bot: bot, NoLogin: len(p.Identities) == 0 && !p.HasAPIKey, LastSeen: "never"}
		v.Enabled = !p.Retired && !v.NoLogin
		if p.LastSeenAt != nil {
			v.LastSeen = timeAgoStr(*p.LastSeenAt)
		}
		views = append(views, v)
	}
	data["People"] = views
	h.render(w, r, "people.html", data)
}

// handlePersonToggle serves POST /people/<relay>/<id>/enable|disable.
// CSRF is checked by requireAuth.
func (h *Handlers) handlePersonToggle(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/people/"), "/")
	if len(parts) != 3 || !personID.MatchString(parts[1]) || (parts[2] != "enable" && parts[2] != "disable") {
		http.NotFound(w, r)
		return
	}
	relay, ok := h.relayByName(parts[0])
	if !ok {
		http.NotFound(w, r)
		return
	}
	id, enable := parts[1], parts[2] == "enable"
	actor := getUser(r)
	client := newRelayClient(relay)

	// Resolve the person first so the audit line names them and an unknown id
	// changes nothing.
	people, err := client.People(r.Context())
	var target *relayPerson
	for i := range people {
		if people[i].UserID == id {
			target = &people[i]
		}
	}
	action := "disable"
	if enable {
		action = "enable"
	}
	result := "ok"
	switch {
	case err != nil:
		result = "error: " + err.Error()
	case target == nil:
		result = "error: person not found"
	default:
		if err := client.SetEnabled(r.Context(), id, enable); err != nil {
			result = "error: " + err.Error()
		}
	}
	name, email := "", ""
	if target != nil {
		name, email = target.Username, target.Email
	}
	slog.Info("people audit", "actor", actor.Username, "actor_id", actor.ID, "relay", relay.Name,
		"person_id", id, "person", name, "email", email, "action", action, "result", result)
	done := "failed"
	if result == "ok" {
		done = action + "d"
	}
	http.Redirect(w, r, "/people?relay="+url.QueryEscape(relay.Name)+"&done="+done, http.StatusSeeOther)
}
