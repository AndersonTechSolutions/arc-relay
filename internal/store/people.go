package store

import (
	"database/sql"
	"errors"
	"time"
)

// ErrProfileNotFound means the requested profile does not exist.
var ErrProfileNotFound = errors.New("profile not found")

// TouchLastSeen records that the user just authenticated. Writes are throttled
// to one per minute per user so a busy MCP client does not write on every call.
func (s *UserStore) TouchLastSeen(uid string) error {
	_, err := s.db.Exec(`UPDATE users SET last_seen_at=CURRENT_TIMESTAMP
 WHERE id=? AND (last_seen_at IS NULL OR last_seen_at < datetime('now','-60 seconds'))`, uid)
	return err
}

// Person is one employee user as shown on the People page.
type Person struct {
	UserID      string          `json:"user_id"`
	Username    string          `json:"username"`
	Email       string          `json:"email"`
	ProfileID   *string         `json:"profile_id"`
	ProfileName string          `json:"profile_name"`
	Retired     bool            `json:"retired"`
	LastSeenAt  *time.Time      `json:"last_seen_at"`
	CreatedAt   time.Time       `json:"created_at"`
	Identities  []*UserIdentity `json:"identities"`
}

// ListPeople returns every plain user (never admins) with identities. A person
// is retired when they have identities and every one is disabled.
func (s *UserStore) ListPeople() ([]*Person, error) {
	rows, err := s.db.Query(`SELECT u.id, u.username, u.default_profile_id, COALESCE(ap.name,''), u.last_seen_at, u.created_at
FROM users u LEFT JOIN agent_profiles ap ON ap.id=u.default_profile_id
WHERE u.role='user' ORDER BY lower(u.username), u.id`)
	if err != nil {
		return nil, err
	}
	var out []*Person
	for rows.Next() {
		p := &Person{Identities: []*UserIdentity{}}
		var seen sql.NullTime
		if err := rows.Scan(&p.UserID, &p.Username, &p.ProfileID, &p.ProfileName, &seen, &p.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if seen.Valid {
			t := seen.Time
			p.LastSeenAt = &t
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	ids, err := s.ListAllIdentities()
	if err != nil {
		return nil, err
	}
	for _, p := range out {
		if list := ids[p.UserID]; len(list) > 0 {
			p.Identities = list
			p.Email = list[0].Email
			p.Retired = true
			for _, i := range list {
				if i.DisabledAt == nil {
					p.Retired = false
					p.Email = i.Email
					break
				}
			}
		}
	}
	return out, nil
}

// UnretireIdentityUser reverses RetireIdentityUser's identity change: it clears
// disabled_at on the user's identities. Sessions and tokens that retirement
// deleted stay deleted, so the person has to sign in again. Safe to repeat.
func (s *UserStore) UnretireIdentityUser(uid string) error {
	var role string
	if err := s.db.QueryRow("SELECT role FROM users WHERE id=?", uid).Scan(&role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		return err
	}
	if role != "user" {
		return ErrUserNotFound
	}
	_, err := s.db.Exec("UPDATE user_identities SET disabled_at=NULL WHERE user_id=?", uid)
	return err
}

// SetPersonProfile sets a plain user's default profile. A nil profileID clears it.
func (s *UserStore) SetPersonProfile(uid string, profileID *string) error {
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
	if profileID != nil {
		var one int
		if err = tx.QueryRow("SELECT 1 FROM agent_profiles WHERE id=?", *profileID).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrProfileNotFound
			}
			return err
		}
	}
	if _, err = tx.Exec("UPDATE users SET default_profile_id=? WHERE id=?", profileID, uid); err != nil {
		return err
	}
	return tx.Commit()
}
