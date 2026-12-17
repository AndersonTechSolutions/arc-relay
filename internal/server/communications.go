package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/comma-compliance/arc-relay/internal/mcp"
)

// Replace caller-supplied attribution after middleware, immediately before dispatch.
func attachCommunicationsOrigin(r *http.Request, server string, req *mcp.Request) error {
	if req.Method != "tools/call" || !odooOriginRegistration(server) {
		return nil
	}
	user := UserFromContext(r.Context())
	if user == nil || user.Username == "" || user.ID == "" {
		return errors.New("missing Relay user")
	}
	origin := map[string]string{"relay_user_id": user.ID, "relay_username": user.Username}
	if key := APIKeyFromContext(r.Context()); key != nil {
		origin["relay_key_id"] = key.ID
		origin["relay_credential"] = key.Name
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(req.Params, &params); err != nil || params == nil {
		return errors.New("invalid call parameters")
	}
	meta := map[string]json.RawMessage{}
	if raw, ok := params["_meta"]; ok {
		if err := json.Unmarshal(raw, &meta); err != nil || meta == nil {
			return errors.New("invalid call metadata")
		}
	}
	meta["andersontech/relayOrigin"], _ = json.Marshal(origin)
	params["_meta"], _ = json.Marshal(meta)
	var err error
	req.Params, err = json.Marshal(params)
	return err
}

func odooOriginRegistration(server string) bool {
	for _, profile := range []string{"drive-bays", "drive-labels", "drive-resolution", "drive-inventory"} {
		if server == profile+"-production" || server == profile+"-staging" {
			return true
		}
	}
	for _, name := range []string{
		"odoo-communications", "odoo-fulfillment", "odoo-helpdesk", "odoo-helpdesk-operator",
		"odoo-inbound", "odoo-itad", "odoo-new-product-gui", "odoo-order-status", "odoo-quick-product",
		"odoo-repair-warranty", "odoo-rma", "odoo-rma-operator",
	} {
		if server == name+"-production" || strings.HasPrefix(server, name+"-staging-") {
			return true
		}
	}
	return false
}
