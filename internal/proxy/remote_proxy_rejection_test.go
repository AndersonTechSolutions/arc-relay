package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/mcp"
	"github.com/comma-compliance/arc-relay/internal/store"
)

func remoteReplying(t *testing.T, status int, body string) *RemoteProxy {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewRemoteProxy("test", store.RemoteConfig{URL: srv.URL, Auth: store.RemoteAuth{Type: "none"}}, nil)
}

func request(method string) *mcp.Request {
	return &mcp.Request{JSONRPC: "2.0", ID: json.RawMessage(`7`), Method: method}
}

func TestRemoteRejectedDiscoverIsMethodNotFound(t *testing.T) {
	p := remoteReplying(t, http.StatusBadRequest, `Bad Request`)
	resp, err := p.Send(context.Background(), request("server/discover"))
	if err != nil {
		t.Fatalf("Send returned proxy error %v; want a JSON-RPC response", err)
	}
	if resp == nil || resp.Error == nil || resp.Error.Code != mcp.ErrCodeMethodNotFound {
		t.Fatalf("resp = %+v; want error code %d", resp, mcp.ErrCodeMethodNotFound)
	}
	if string(resp.ID) != "7" {
		t.Errorf("resp.ID = %s; want 7", resp.ID)
	}
}

func TestRemoteJSONRPCErrorBodyPassesThrough(t *testing.T) {
	p := remoteReplying(t, http.StatusBadRequest, `{"jsonrpc":"2.0","id":null,"error":{"code":-32602,"message":"bad params"}}`)
	resp, err := p.Send(context.Background(), request("tools/call"))
	if err != nil {
		t.Fatalf("Send returned proxy error %v; want the server's JSON-RPC error", err)
	}
	if resp.Error == nil || resp.Error.Code != -32602 || resp.Error.Message != "bad params" {
		t.Fatalf("resp.Error = %+v; want -32602 bad params", resp.Error)
	}
	if string(resp.ID) != "7" {
		t.Errorf("resp.ID = %s; want the request id 7", resp.ID)
	}
}

func TestRemoteRealFailuresStayErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		method string
	}{
		{"400 on a required method", http.StatusBadRequest, "tools/call"},
		{"503 on discover", http.StatusServiceUnavailable, "server/discover"},
		{"403 on discover", http.StatusForbidden, "server/discover"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := remoteReplying(t, tc.status, `nope`)
			if _, err := p.Send(context.Background(), request(tc.method)); err == nil {
				t.Fatalf("Send succeeded; want a proxy error for HTTP %d", tc.status)
			}
		})
	}
}
