package server

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

func TestDriveProfileGrants(t *testing.T) {
	db := testutil.OpenTestDB(t)
	profiles := store.NewProfileStore(db)
	srv := &Server{profileStore: profiles, accessStore: store.NewAccessStore(db)}
	const serverID = "itad"
	const serverName = "drive-resolution-staging"
	_, err := db.Exec(`INSERT INTO servers (id,name,display_name,server_type,config,status,created_at,updated_at)
 VALUES (?,?,'ITAD staging','stdio','{}','stopped',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, serverID, serverName)
	if err != nil {
		t.Fatal(err)
	}
	tools := []string{"itad_drive_lookup", "itad_drive_conflicts", "itad_drive_investigate", "itad_drive_resolution_preview", "itad_drive_resolution_history", "itad_drive_resolution_confirm"}
	reader, err := profiles.Create("itad-reader", "")
	if err != nil {
		t.Fatal(err)
	}
	operator, err := profiles.Create("itad-operator", "")
	if err != nil {
		t.Fatal(err)
	}
	for i, tool := range tools {
		if err := srv.accessStore.SetTier(serverID, "tool", tool, "admin"); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			if err := profiles.SetPermission(reader.ID, serverID, "tool", tool); err != nil {
				t.Fatal(err)
			}
		}
		if i < 5 {
			if err := profiles.SetPermission(operator.ID, serverID, "tool", tool); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, tc := range []struct {
		id      string
		profile *string
		grants  []string
	}{
		{"reader", &reader.ID, tools[:2]},
		{"operator", &operator.ID, tools[:5]},
		{"legacy", nil, nil},
	} {
		t.Run(tc.id, func(t *testing.T) {
			user := &store.User{ID: tc.id, Username: tc.id, Role: "user", AccessLevel: "write", ProfileID: tc.profile}
			r := httptest.NewRequest("POST", "/mcp/"+serverID, nil)
			r = r.WithContext(WithUser(r.Context(), user))
			if tc.profile != nil {
				discovered := decodeToolNames(t, srv.filterListResponse(makeToolsResp(t, tools...), "tools/list", user, serverID))
				if !slices.Equal(discovered, tc.grants) {
					t.Fatalf("discovered %v, want %v", discovered, tc.grants)
				}
			}
			for _, tool := range tools {
				req := &mcp.Request{
					Method: "tools/call",
					Params: []byte(`{"name":"` + tool + `","arguments":{},"_meta":{"andersontech/relayOrigin":{"relay_user_id":"forged"}}}`),
				}
				allowed := srv.checkEndpointAccess(r, serverID, req) == nil
				if allowed != slices.Contains(tc.grants, tool) {
					t.Fatalf("unexpected invocation permission for %s", tool)
				}
				if !allowed {
					continue
				}
				if err := attachCommunicationsOrigin(r, serverName, req); err != nil {
					t.Fatal(err)
				}
				var params struct {
					Meta map[string]map[string]string `json:"_meta"`
				}
				if err := json.Unmarshal(req.Params, &params); err != nil {
					t.Fatal(err)
				}
				if got := params.Meta["andersontech/relayOrigin"]["relay_user_id"]; got != user.ID {
					t.Fatalf("Relay origin %q, want %q", got, user.ID)
				}
			}
		})
	}

	if err := profiles.SetPermission(operator.ID, serverID, "tool", "itad_drive_resolution_confirm"); err != nil {
		t.Fatal(err)
	}
	user := &store.User{ID: "operator", Role: "user", ProfileID: &operator.ID}
	r := httptest.NewRequest("POST", "/mcp/"+serverID, nil)
	r = r.WithContext(WithUser(r.Context(), user))
	req := &mcp.Request{Method: "tools/call", Params: []byte(`{"name":"itad_drive_resolution_confirm","arguments":{}}`)}
	if srv.checkEndpointAccess(r, serverID, req) != nil {
		t.Fatal("explicit resolution grant did not enable invocation")
	}
}
