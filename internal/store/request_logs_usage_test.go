package store

import (
	"testing"
	"time"
)

func TestServerUsageByID(t *testing.T) {
	db := openTestDB(t)
	rl := NewRequestLogStore(db)
	ss := NewServerStore(db, NewConfigEncryptor(""))
	a := &Server{Name: "aa", DisplayName: "a", ServerType: ServerTypeHTTP, Config: []byte(`{"url":"http://x"}`)}
	b := &Server{Name: "bb", DisplayName: "b", ServerType: ServerTypeHTTP, Config: []byte(`{"url":"http://y"}`)}
	if err := ss.Create(a); err != nil {
		t.Fatal(err)
	}
	if err := ss.Create(b); err != nil {
		t.Fatal(err)
	}
	u, err := NewUserStore(db).Create("usage-user", "pw", "user")
	if err != nil {
		t.Fatal(err)
	}
	for _, ago := range []time.Duration{time.Hour, 3 * 24 * time.Hour, 10 * 24 * time.Hour} {

		if err := rl.Create(&RequestLog{ServerID: a.ID, UserID: u.ID, Method: "tools/call", Timestamp: time.Now().Add(-ago)}); err != nil {
			t.Fatal(err)
		}
	}
	// Rows written in a non-UTC zone (as time.Now() is in production) still
	// count, and the newest one is the last-used time.
	zone := time.FixedZone("EST", -5*3600)
	recent := time.Now().Add(-10 * time.Minute).In(zone)
	if err := rl.Create(&RequestLog{ServerID: b.ID, UserID: u.ID, Method: "tools/call", Timestamp: recent}); err != nil {
		t.Fatal(err)
	}
	got, err := rl.ServerUsageByID()
	if err != nil {
		t.Fatal(err)
	}
	if u := got[a.ID]; u.Calls7d != 2 || u.LastUsed == nil || time.Since(*u.LastUsed) > 2*time.Hour {
		t.Fatalf("a: %+v", u)
	}
	ub := got[b.ID]
	if ub.Calls7d != 1 || ub.LastUsed == nil || ub.LastUsed.Sub(recent).Abs() > time.Second {
		t.Fatalf("b (non-UTC row): %+v want last used %v", ub, recent)
	}
}
