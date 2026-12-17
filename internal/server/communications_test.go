package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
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
