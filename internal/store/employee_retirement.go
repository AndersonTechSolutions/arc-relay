package store

import (
	"database/sql"
	"errors"
)

func (s *UserStore) EmployeeRetired(uid string) (bool, error) {
	var found bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM employee_retirements WHERE user_id=?)", uid).Scan(&found)
	return found, err
}

// RetireEmployee is restricted to one registration with an exclusive profile.
func (s *UserStore) RetireEmployee(uid, registration string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var existing string
	if err = tx.QueryRow("INSERT INTO employee_retirements(user_id,registration) VALUES(?,?) ON CONFLICT(user_id) DO UPDATE SET user_id=excluded.user_id RETURNING registration", uid, registration).Scan(&existing); err != nil {
		return err
	}
	if existing != registration {
		return errors.New("registration mismatch")
	}
	var profile string
	err = tx.QueryRow(`SELECT u.default_profile_id FROM users u JOIN servers s ON s.name=? AND s.server_type='http'
 WHERE u.id=? AND u.role='user' AND (SELECT count(*) FROM servers)=1
 AND NOT EXISTS(SELECT 1 FROM users WHERE default_profile_id=u.default_profile_id AND id<>u.id)
 AND NOT EXISTS(SELECT 1 FROM api_keys WHERE profile_id=u.default_profile_id AND user_id<>u.id)
 `, registration, uid).Scan(&profile)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM profile_permissions WHERE profile_id=?", profile); err != nil {
		return err
	}
	for _, q := range []string{"DELETE FROM sessions WHERE user_id=?", "DELETE FROM oauth_tokens WHERE user_id=?", "DELETE FROM invite_tokens WHERE redeemed_user_id=? OR profile_id=(SELECT default_profile_id FROM users WHERE id=?1)", "DELETE FROM api_keys WHERE user_id=?", "UPDATE users SET password_hash='!',must_change_password=0 WHERE id=?"} {
		if _, err = tx.Exec(q, uid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IsDisabled reports whether the user was disabled by an admin (RetireIdentityUser).
// A missing user counts as disabled.
func (s *UserStore) IsDisabled(uid string) (bool, error) {
	var disabled bool
	err := s.db.QueryRow("SELECT disabled_at IS NOT NULL FROM users WHERE id=?", uid).Scan(&disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return disabled, err
}

// RetireIdentityUser is the multi-user form of retirement: it disables the
// user (every credential stops working: API keys are blocked, not deleted),
// disables one plain user's identities and revokes that user's sessions and OAuth tokens.
// The shared relay and every other user are untouched. Safe to repeat.
func (s *UserStore) RetireIdentityUser(uid string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var role string
	if err = tx.QueryRow("SELECT role FROM users WHERE id=?", uid).Scan(&role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		return err
	}
	if role != "user" {
		return ErrUserNotFound
	}
	for _, q := range []string{
		"UPDATE users SET disabled_at=COALESCE(disabled_at,CURRENT_TIMESTAMP) WHERE id=?",
		"UPDATE user_identities SET disabled_at=COALESCE(disabled_at,CURRENT_TIMESTAMP) WHERE user_id=?",
		"DELETE FROM sessions WHERE user_id=?",
		"DELETE FROM oauth_tokens WHERE user_id=?",
		"DELETE FROM oauth_refresh_tokens WHERE user_id=?",
	} {
		if _, err = tx.Exec(q, uid); err != nil {
			return err
		}
	}
	return tx.Commit()
}
