package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrIdentityTaken means the (provider, subject) pair is linked to another user.
var ErrIdentityTaken = errors.New("identity already linked to another user")

// ErrUserNotFound means the target user does not exist or is not a plain user.
var ErrUserNotFound = errors.New("user not found")

type UserIdentity struct {
	Provider   string     `json:"provider"`
	Subject    string     `json:"subject"`
	Email      string     `json:"email"`
	UserID     string     `json:"user_id"`
	CreatedAt  time.Time  `json:"created_at"`
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
}

// LinkIdentity links (provider, subject, email) to userID. Re-linking the same
// user re-enables a disabled identity; linking another user's subject fails.
func (s *UserStore) LinkIdentity(userID, provider, subject, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	res, err := s.db.Exec(`INSERT INTO user_identities(provider,subject,email,user_id)
SELECT ?,?,?,id FROM users WHERE id=?
ON CONFLICT(provider,subject) DO UPDATE SET email=excluded.email, disabled_at=NULL
 WHERE user_identities.user_id=excluded.user_id`, provider, subject, email, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var owner string
	err = s.db.QueryRow("SELECT user_id FROM user_identities WHERE provider=? AND subject=?", provider, subject).Scan(&owner)
	if err == sql.ErrNoRows {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	return ErrIdentityTaken
}

// UnlinkIdentity deletes the link. It reports whether a row was removed.
func (s *UserStore) UnlinkIdentity(userID, provider, subject string) (bool, error) {
	res, err := s.db.Exec("DELETE FROM user_identities WHERE user_id=? AND provider=? AND subject=?", userID, provider, subject)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *UserStore) ListIdentities(userID string) ([]*UserIdentity, error) {
	rows, err := s.db.Query("SELECT provider,subject,email,user_id,created_at,disabled_at FROM user_identities WHERE user_id=? ORDER BY created_at,subject", userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*UserIdentity
	for rows.Next() {
		i := &UserIdentity{}
		if err := rows.Scan(&i.Provider, &i.Subject, &i.Email, &i.UserID, &i.CreatedAt, &i.DisabledAt); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ListAllIdentities groups every identity by user ID (for the users page).
func (s *UserStore) ListAllIdentities() (map[string][]*UserIdentity, error) {
	rows, err := s.db.Query("SELECT provider,subject,email,user_id,created_at,disabled_at FROM user_identities ORDER BY created_at,subject")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]*UserIdentity{}
	for rows.Next() {
		i := &UserIdentity{}
		if err := rows.Scan(&i.Provider, &i.Subject, &i.Email, &i.UserID, &i.CreatedAt, &i.DisabledAt); err != nil {
			return nil, err
		}
		out[i.UserID] = append(out[i.UserID], i)
	}
	return out, rows.Err()
}

// ResolveIdentity returns the user linked to an enabled (provider, subject)
// whose stored email matches. Unknown, disabled or mismatched returns nil.
func (s *UserStore) ResolveIdentity(provider, subject, email string) (*User, error) {
	var uid string
	err := s.db.QueryRow("SELECT user_id FROM user_identities WHERE provider=? AND subject=? AND email=? AND disabled_at IS NULL",
		provider, subject, strings.ToLower(strings.TrimSpace(email))).Scan(&uid)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Get(uid)
}
