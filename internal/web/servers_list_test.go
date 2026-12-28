package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/comma-compliance/arc-relay/internal/store"
)

// TestServersList_NotARedirect verifies that GET /servers as an admin returns
// 200 and not a redirect, even when the server list is empty.
func TestServersList_NotARedirect(t *testing.T) {
	rig := newDashRig(t)

	req := rig.adminReq(t, "GET", "/servers", nil)
	rw := httptest.NewRecorder()
	rig.h.handleServersList(rw, req)

	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
}

// TestServersList_AdminSummaryAndTable seeds 4 servers with mixed statuses and
// verifies that the summary bar and table rows reflect the full set.
func TestServersList_AdminSummaryAndTable(t *testing.T) {
	rig := newDashRig(t)

	// Seed 4 servers: 2 running, 1 error, 1 stopped
	_ = seedServer(t, rig, "alpha-server", store.StatusRunning)
	_ = seedServer(t, rig, "beta-server", store.StatusRunning)
	_ = seedServer(t, rig, "gamma-server", store.StatusError)
	_ = seedServer(t, rig, "delta-server", store.StatusStopped)

	req := rig.adminReq(t, "GET", "/servers", nil)
	rw := httptest.NewRecorder()
	rig.h.handleServersList(rw, req)

	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rw.Code, rw.Body.String())
	}

	body := rw.Body.String()

	// Summary stats — the template emits e.g. <strong>4</strong> total
	if !strings.Contains(body, ">4<") {
		t.Errorf("body missing '4 total'; body excerpt: %.500s", body)
	}
	if !strings.Contains(body, ">2<") {
		t.Errorf("body missing '2 running'")
	}
	if !strings.Contains(body, "errored") {
		t.Errorf("body missing 'errored' label")
	}
	if !strings.Contains(body, "stopped") {
		t.Errorf("body missing 'stopped' label")
	}
	if !strings.Contains(body, "running") {
		t.Errorf("body missing 'running' label")
	}

	// Verify each server's display name appears in the table
	for _, name := range []string{"alpha-server", "beta-server", "gamma-server", "delta-server"} {
		if !strings.Contains(body, name) {
			t.Errorf("body missing server display name %q", name)
		}
	}
}

// TestServersList_NonAdminScopedSummary seeds 3 running servers but grants the
// non-admin user profile access to only 1 of them; the summary must show "1 total".
func TestServersList_NonAdminScopedSummary(t *testing.T) {
	rig := newDashRig(t)

	srv1 := seedServer(t, rig, "pub-server", store.StatusRunning)
	srv2 := seedServer(t, rig, "priv-server-a", store.StatusRunning)
	srv3 := seedServer(t, rig, "priv-server-b", store.StatusRunning)
	_ = srv2
	_ = srv3

	// Create a non-admin user
	nonAdmin, err := rig.users.Create("nonadmin-user", "pw", "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	// Create a profile and grant access to only srv1.
	// endpoint_type must be one of 'tool', 'resource', 'prompt' per DB CHECK constraint.
	profileStore := store.NewProfileStore(rig.testDB)
	profile, err := profileStore.Create("test-profile", "")
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	if err := profileStore.SetPermission(profile.ID, srv1.ID, "tool", "some-tool"); err != nil {
		t.Fatalf("SetPermission: %v", err)
	}

	// Link the profile to the non-admin user in the context used by handleServersList.
	nonAdmin.ProfileID = &profile.ID

	// Wire the profileStore into handlers so accessibleServers can resolve it.
	rig.h.profileStore = profileStore

	req := rig.userReq(t, nonAdmin, "GET", "/servers", nil)
	rw := httptest.NewRecorder()
	rig.h.handleServersList(rw, req)

	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rw.Code, rw.Body.String())
	}

	body := rw.Body.String()

	// Should see "1 total" for the scoped user, not "3 total"
	if strings.Contains(body, ">3<") {
		t.Errorf("body should not contain 3 total; non-admin should see only 1 server")
	}
	if !strings.Contains(body, ">1<") {
		t.Errorf("body should contain 1 total for non-admin with 1 permitted server; body=%.800s", body)
	}

	// The accessible server's name should appear
	if !strings.Contains(body, "pub-server") {
		t.Errorf("body missing accessible server 'pub-server'")
	}
	// The inaccessible servers should NOT appear
	if strings.Contains(body, "priv-server-a") || strings.Contains(body, "priv-server-b") {
		t.Errorf("body should not contain inaccessible servers for non-admin user")
	}
}

func logCall(t *testing.T, rig *dashRig, serverID string, ago time.Duration) {
	t.Helper()
	if err := rig.h.requestLogs.Create(&store.RequestLog{ServerID: serverID, UserID: rig.admin.ID, Method: "tools/call", Status: "ok", Timestamp: time.Now().Add(-ago)}); err != nil {
		t.Fatalf("log: %v", err)
	}
}

func serversBody(t *testing.T, rig *dashRig, query string) string {
	t.Helper()
	rw := httptest.NewRecorder()
	rig.h.handleServersList(rw, rig.adminReq(t, "GET", "/servers"+query, nil))
	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d", rw.Code)
	}
	return rw.Body.String()
}

func TestServersList_LastUsedCallsAndFilters(t *testing.T) {
	rig := newDashRig(t)
	rig.h.requestLogs = store.NewRequestLogStore(rig.testDB)
	busy := seedServer(t, rig, "busy-srv", store.StatusRunning)
	old := seedServer(t, rig, "old-srv", store.StatusRunning)
	idle := seedServer(t, rig, "idle-srv", store.StatusStopped)
	broken := seedServer(t, rig, "broken-srv", store.StatusError)
	sick := seedServer(t, rig, "sick-srv", store.StatusRunning)
	if err := rig.serverStore.UpdateHealth(sick.ID, store.HealthUnhealthy, "401 from Odoo"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		logCall(t, rig, busy.ID, time.Duration(i+1)*time.Hour+30*time.Second)
	}
	logCall(t, rig, busy.ID, 20*24*time.Hour) // total 4, 7-day 3
	logCall(t, rig, old.ID, 45*24*time.Hour)  // used, but not in 30 days
	logCall(t, rig, broken.ID, 2*24*time.Hour)
	logCall(t, rig, sick.ID, time.Hour)
	_ = idle

	all := serversBody(t, rig, "")
	for _, want := range []string{"Last used", "7-day calls", "1h ago", "never", "Problems 2", "Unused 30 days 2", "All 5"} {
		if !strings.Contains(all, want) {
			t.Errorf("all view missing %q", want)
		}
	}
	has := func(body string, names ...string) map[string]bool {
		m := map[string]bool{}
		for _, n := range []string{"busy-srv", "old-srv", "idle-srv", "broken-srv", "sick-srv"} {
			m[n] = strings.Contains(body, ">"+n+"<")
		}
		for _, n := range names {
			if !m[n] {
				t.Errorf("expected %s", n)
			}
			delete(m, n)
		}
		for n, shown := range m {
			if shown {
				t.Errorf("unexpected %s", n)
			}
		}
		return nil
	}
	has(all, "busy-srv", "old-srv", "idle-srv", "broken-srv", "sick-srv")
	has(serversBody(t, rig, "?filter=problems"), "broken-srv", "sick-srv")
	has(serversBody(t, rig, "?filter=unused"), "old-srv", "idle-srv")
	has(serversBody(t, rig, "?filter=all"), "busy-srv", "old-srv", "idle-srv", "broken-srv", "sick-srv")
	has(serversBody(t, rig, "?filter=bogus"), "busy-srv", "old-srv", "idle-srv", "broken-srv", "sick-srv")
}

func TestServersList_NonAdminHasNoUsageColumnsOrFilters(t *testing.T) {
	rig := newDashRig(t)
	rig.h.requestLogs = store.NewRequestLogStore(rig.testDB)
	srv := seedServer(t, rig, "pub-srv", store.StatusRunning)
	logCall(t, rig, srv.ID, time.Hour)
	nonAdmin, _ := rig.users.Create("na", "pw", "user")
	ps := store.NewProfileStore(rig.testDB)
	p, _ := ps.Create("p", "")
	_ = ps.SetPermission(p.ID, srv.ID, "tool", "t")
	nonAdmin.ProfileID = &p.ID
	rig.h.profileStore = ps
	rw := httptest.NewRecorder()
	rig.h.handleServersList(rw, rig.userReq(t, nonAdmin, "GET", "/servers?filter=problems", nil))
	body := rw.Body.String()
	if strings.Contains(body, "Last used") || strings.Contains(body, "7-day") || strings.Contains(body, "Unused 30") {
		t.Error("non-admin sees admin usage data")
	}
	if !strings.Contains(body, "pub-srv") {
		t.Error("non-admin filter must not hide servers")
	}
}

func TestServersList_ProblemReasonShownToAdminsOnly(t *testing.T) {
	rig := newDashRig(t)
	rig.h.requestLogs = store.NewRequestLogStore(rig.testDB)
	sick := seedServer(t, rig, "sick-srv", store.StatusRunning)
	if err := rig.serverStore.UpdateHealth(sick.ID, store.HealthUnhealthy, "401 from Odoo <script>alert(1)</script>"); err != nil {
		t.Fatal(err)
	}
	broken := seedServer(t, rig, "broken-srv", store.StatusError)
	long := strings.Repeat("boom ", 80)
	if err := rig.serverStore.UpdateStatus(broken.ID, store.StatusError, long); err != nil {
		t.Fatal(err)
	}
	fine := seedServer(t, rig, "fine-srv", store.StatusRunning)
	_ = fine

	body := serversBody(t, rig, "")
	if !strings.Contains(body, "401 from Odoo &lt;script&gt;alert(1)&lt;/script&gt;") || strings.Contains(body, "<script>alert(1)") {
		t.Errorf("health error missing or not escaped")
	}
	if !strings.Contains(body, "…") {
		t.Errorf("long reason not truncated")
	}
	if !strings.Contains(body, `title="`+strings.TrimSpace(long)) {
		t.Errorf("full reason missing from title")
	}
	if strings.Count(body, "boom boom") == 0 || strings.Contains(strings.SplitN(body, `title="`, 2)[0], strings.TrimSpace(long)) {
		t.Errorf("visible text should be truncated")
	}

	nonAdmin, _ := rig.users.Create("na2", "pw", "user")
	ps := store.NewProfileStore(rig.testDB)
	p, _ := ps.Create("p2", "")
	_ = ps.SetPermission(p.ID, sick.ID, "tool", "t")
	nonAdmin.ProfileID = &p.ID
	rig.h.profileStore = ps
	rw := httptest.NewRecorder()
	rig.h.handleServersList(rw, rig.userReq(t, nonAdmin, "GET", "/servers", nil))
	if strings.Contains(rw.Body.String(), "401 from Odoo") {
		t.Error("non-admin sees problem reason")
	}
}

func TestServersList_LastUsedNotNeverForRealLogRow(t *testing.T) {
	rig := newDashRig(t)
	rig.h.requestLogs = store.NewRequestLogStore(rig.testDB)
	srv := seedServer(t, rig, "zone-srv", store.StatusRunning)
	// Written by the real store method, in a non-UTC zone.
	zone := time.FixedZone("EST", -5*3600)
	// 30s past the hour: SQLite rounds to the millisecond, so exactly 3h can read as "2h ago".
	if err := rig.h.requestLogs.Create(&store.RequestLog{ServerID: srv.ID, UserID: rig.admin.ID, Method: "tools/call", Status: "ok", Timestamp: time.Now().Add(-3*time.Hour - 30*time.Second).In(zone)}); err != nil {
		t.Fatal(err)
	}
	body := serversBody(t, rig, "")
	if !strings.Contains(body, "3h ago") || strings.Contains(body, "never") {
		t.Errorf("last used wrong: want 3h ago, not never")
	}
	if !strings.Contains(body, "Unused 30 days 0") {
		t.Errorf("a used server was counted as unused")
	}
	if strings.Contains(serversBody(t, rig, "?filter=unused"), ">zone-srv<") {
		t.Errorf("used server listed under Unused")
	}
}
