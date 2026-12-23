package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

func TestDriveOriginRegistration(t *testing.T) {
	for _, profile := range []string{"drive-bays", "drive-labels", "drive-resolution", "drive-inventory"} {
		for _, env := range []string{"production", "staging"} {
			name := profile + "-" + env
			t.Run(name, func(t *testing.T) {
				testCommunicationsOrigin(t, name, `{"name":"drive_list_bays","arguments":{"body":"unchanged"},"_meta":{"progressToken":"p","andersontech/relayOrigin":{"relay_username":"fake"}}}`)
				if odooOriginRegistration(name+"-other") || odooOriginRegistration("other-"+name) {
					t.Fatal("unregistered name trusted")
				}
			})
		}
	}
}

func TestCommunicationsOrigin(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	raw := `{"name":"submit_odoo_draft","arguments":{"body":"unchanged"},"_meta":{"progressToken":"p","andersontech/relayOrigin":{"relay_username":"fake"}}}`
	req := &mcp.Request{Method: "tools/call", Params: []byte(raw)}
	if attachCommunicationsOrigin(r, "other", req) != nil || string(req.Params) != raw {
		t.Fatal("unrelated server changed")
	}
	for _, server := range []string{
		"odoo-communications-production",
		"odoo-communications-staging-test",
		"odoo-fulfillment-production",
		"odoo-fulfillment-staging-test",
		"odoo-helpdesk-production",
		"odoo-helpdesk-staging-test",
		"odoo-helpdesk-operator-production",
		"odoo-helpdesk-operator-staging-test",
		"odoo-inbound-production",
		"odoo-inbound-staging-test",
		"odoo-itad-production",
		"odoo-itad-staging-test",
		"odoo-new-product-gui-production",
		"odoo-new-product-gui-staging-test",
		"odoo-order-status-production",
		"odoo-plastic-bin-production",
		"odoo-plastic-bin-staging-test",
		"odoo-order-status-staging-test",
		"odoo-quick-product-production",
		"odoo-quick-product-staging-test",
		"odoo-repair-warranty-production",
		"odoo-repair-warranty-staging-test",
		"odoo-rma-production",
		"odoo-rma-staging-test",
		"odoo-rma-operator-production",
		"odoo-rma-operator-staging-test",
	} {
		t.Run(server, func(t *testing.T) {
			testCommunicationsOrigin(t, server, raw)
		})
	}
}

func testCommunicationsOrigin(t *testing.T, server, raw string) {
	t.Helper()
	r := httptest.NewRequest("POST", "/", nil)
	req := &mcp.Request{Method: "tools/call", Params: []byte(raw)}
	if attachCommunicationsOrigin(r, server, req) == nil {
		t.Fatal("missing user")
	}
	r = r.WithContext(WithUser(r.Context(), &store.User{ID: "u", Username: "ian"}))
	for _, useKey := range []bool{true, false} {
		caller := r
		req.Params = []byte(raw)
		if useKey {
			caller = r.WithContext(WithAPIKey(r.Context(), &store.APIKey{ID: "k", Name: "Agent", KeyHash: "private"}))
		}
		if err := attachCommunicationsOrigin(caller, server, req); err != nil {
			t.Fatal(err)
		}
		var data struct {
			Meta struct {
				Origin   map[string]string `json:"andersontech/relayOrigin"`
				Progress string            `json:"progressToken"`
			} `json:"_meta"`
			Arguments map[string]string
		}
		if err := json.Unmarshal(req.Params, &data); err != nil {
			t.Fatal(err)
		}
		o := data.Meta.Origin
		if data.Meta.Progress != "p" || data.Arguments["body"] != "unchanged" || o["relay_username"] != "ian" || o["relay_user_id"] != "u" {
			t.Fatal("missing identity or changed payload")
		}
		if useKey && (len(o) != 4 || o["relay_key_id"] != "k" || o["relay_credential"] != "Agent") || !useKey && len(o) != 2 {
			t.Fatal("unexpected key attribution")
		}
	}
}

func TestEmployeeRegistrationOrigin(t *testing.T) {
	for _, profile := range []string{"catalog", "inventory", "printing", "plastic-bin", "repair-operator", "quick-product", "messaging", "seller-offers", "shipping-quote"} {
		for _, env := range []string{"staging", "production"} {
			name := "odoo-" + profile + "-" + env + "-user-u123"
			testCommunicationsOrigin(t, name, `{"name":"lookup","arguments":{"body":"unchanged"},"_meta":{"progressToken":"p","andersontech/relayOrigin":{"relay_user_id":"fake"}}}`)
		}
	}
	for _, name := range []string{"odoo-catalog-production-user-", "odoo-unknown-production-user-u", "odoo-printing-production-user-u/other", "odoo-messaging-production", "odoo-messaging-staging-x", "odoo-seller-offers-production", "odoo-seller-offers-staging-user-", "odoo-shipping-quote-production", "odoo-shipping-quote-staging-user-"} {
		if odooOriginRegistration(name) {
			t.Errorf("unexpected registration %s", name)
		}
	}
}

func TestEmployeeGrants(t *testing.T) {
	db := testutil.OpenTestDB(t)
	s := &Server{profileStore: store.NewProfileStore(db)}
	const server = "odoo-plastic-bin-production-user-a"
	if _, err := db.Exec(`INSERT INTO servers (id,name,display_name,server_type,config,status,created_at,updated_at) VALUES ('s',?,'bins','stdio','{}','stopped',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, server); err != nil {
		t.Fatal(err)
	}
	p, err := s.profileStore.Create("employee", "")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", nil)
	r = r.WithContext(WithUser(r.Context(), &store.User{ID: "a", Username: "alice", Role: "admin", ProfileID: &p.ID}))
	req := &mcp.Request{Method: "tools/list"}
	if err := attachCommunicationsOrigin(r, server, req); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Meta map[string]map[string]string `json:"_meta"`
	}
	if json.Unmarshal(req.Params, &list) != nil || list.Meta["andersontech/relayOrigin"]["relay_user_id"] != "a" {
		t.Fatal("missing list origin")
	}
	req.Method = "tools/call"
	req.Params = json.RawMessage(`{"name":"create_plastic_bins","arguments":{"printer_id":4}}`)
	for _, name := range []string{"create_plastic_bins", "print_plastic_bin_labels"} {
		if s.employeeCallAllowed(r, "s", req) {
			t.Fatalf("allowed without %s", name)
		}
		if err := s.profileStore.SetPermission(p.ID, "s", "tool", name); err != nil {
			t.Fatal(err)
		}
	}
	if !s.employeeCallAllowed(r, "s", req) {
		t.Fatal("denied with both grants")
	}
}

func TestEmployeeDiscoveryRequiresProfile(t *testing.T) {
	s := &Server{}
	result := &mcp.Response{Result: json.RawMessage(`{"tools":[{"name":"product_update"}]}`)}
	filtered := s.filterProfileList(result, "tools/list", &store.User{Role: "admin"}, "s", true)
	if string(filtered.Result) != `{"tools":[]}` {
		t.Fatal("employee tools visible without grants")
	}
}
