package store_test

import (
	"errors"
	"testing"

	"github.com/comma-compliance/arc-relay/internal/store"
	"github.com/comma-compliance/arc-relay/internal/testutil"
)

func TestUserIdentities(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	a, _ := us.Create("alice", "pw", "user")
	b, _ := us.Create("bob", "pw", "user")

	if u, err := us.ResolveIdentity("keycloak", "sub-a", "alice@andersontechsolutions.com"); err != nil || u != nil {
		t.Fatal("unknown subject resolved", u, err)
	}
	if err := us.LinkIdentity(a.ID, "keycloak", "sub-a", " Alice@AndersonTechSolutions.com "); err != nil {
		t.Fatal(err)
	}
	if u, err := us.ResolveIdentity("keycloak", "sub-a", "ALICE@andersontechsolutions.com"); err != nil || u == nil || u.ID != a.ID {
		t.Fatal("linked identity did not resolve", u, err)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-a", "other@andersontechsolutions.com"); u != nil {
		t.Fatal("email mismatch resolved")
	}
	if u, _ := us.ResolveIdentity("other", "sub-a", "alice@andersontechsolutions.com"); u != nil {
		t.Fatal("wrong provider resolved")
	}
	if err := us.LinkIdentity(b.ID, "keycloak", "sub-a", "alice@andersontechsolutions.com"); !errors.Is(err, store.ErrIdentityTaken) {
		t.Fatalf("expected ErrIdentityTaken, got %v", err)
	}
	if err := us.LinkIdentity("missing", "keycloak", "sub-z", "z@andersontechsolutions.com"); !errors.Is(err, store.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
	}
	if err := us.LinkIdentity(a.ID, "keycloak", "sub-a", "alice@andersontechsolutions.com"); err != nil {
		t.Fatal("relinking same user must be idempotent", err)
	}

	list, err := us.ListIdentities(a.ID)
	if err != nil || len(list) != 1 || list[0].Subject != "sub-a" || list[0].Email != "alice@andersontechsolutions.com" {
		t.Fatal("list", list, err)
	}
	all, err := us.ListAllIdentities()
	if err != nil || len(all[a.ID]) != 1 || len(all[b.ID]) != 0 {
		t.Fatal("list all", all, err)
	}

	if removed, err := us.UnlinkIdentity(b.ID, "keycloak", "sub-a"); err != nil || removed {
		t.Fatal("another user's unlink must not remove", removed, err)
	}
	if removed, err := us.UnlinkIdentity(a.ID, "keycloak", "sub-a"); err != nil || !removed {
		t.Fatal("unlink", removed, err)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-a", "alice@andersontechsolutions.com"); u != nil {
		t.Fatal("unlinked identity resolved")
	}
}

func TestRetireIdentityUser(t *testing.T) {
	db := testutil.OpenTestDB(t)
	us := store.NewUserStore(db)
	a, _ := us.Create("alice", "pw", "user")
	b, _ := us.Create("bob", "pw", "user")
	admin, _ := us.Create("root", "pw", "admin")
	for _, u := range []*store.User{a, b} {
		if err := us.LinkIdentity(u.ID, "keycloak", "sub-"+u.Username, u.Username+"@andersontechsolutions.com"); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			"INSERT INTO sessions(id,user_id,expires_at) VALUES('s-'||?1,?1,CURRENT_TIMESTAMP)",
			"INSERT INTO oauth_tokens(token_hash,user_id,client_id,expires_at) VALUES('t-'||?1,?1,'c',CURRENT_TIMESTAMP)",
			"INSERT INTO oauth_refresh_tokens(token_hash,user_id,client_id,expires_at) VALUES('r-'||?1,?1,'c',CURRENT_TIMESTAMP)",
		} {
			if _, err := db.Exec(q, u.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < 2; i++ { // repeatable
		if err := us.RetireIdentityUser(a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-alice", "alice@andersontechsolutions.com"); u != nil {
		t.Fatal("retired identity still resolves")
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-bob", "bob@andersontechsolutions.com"); u == nil {
		t.Fatal("other user was affected")
	}
	count := func(table, uid string) int {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM "+table+" WHERE user_id=?", uid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, table := range []string{"sessions", "oauth_tokens", "oauth_refresh_tokens"} {
		if count(table, a.ID) != 0 || count(table, b.ID) != 1 {
			t.Fatal(table, "revocation scope wrong")
		}
	}
	// A retired subject stays denied after relinking is not requested, but the row is kept.
	if l, _ := us.ListIdentities(a.ID); len(l) != 1 || l[0].DisabledAt == nil {
		t.Fatal("identity row should remain, disabled")
	}
	if err := us.RetireIdentityUser(admin.ID); !errors.Is(err, store.ErrUserNotFound) {
		t.Fatal("admin must not be retirable", err)
	}
	if err := us.RetireIdentityUser("missing"); !errors.Is(err, store.ErrUserNotFound) {
		t.Fatal("missing user", err)
	}
	// Re-linking the same user re-enables.
	if err := us.LinkIdentity(a.ID, "keycloak", "sub-alice", "alice@andersontechsolutions.com"); err != nil {
		t.Fatal(err)
	}
	if u, _ := us.ResolveIdentity("keycloak", "sub-alice", "alice@andersontechsolutions.com"); u == nil {
		t.Fatal("relink should re-enable")
	}
}
