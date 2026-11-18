package store

import "context"

// User is the persisted identity and its gateway permissions.
type User struct {
	ID             string
	Role           string
	CanReadPayload bool
}

// UpsertSSOUser shares provisioning between browser and bearer sign-ins. Without
// group-managed permissions, existing permissions remain under Owner control.
func (s *Store) UpsertSSOUser(ctx context.Context, issuer, subject, email, role string, payload, managed bool) (User, error) {
	var u User
	err := s.DB.QueryRow(ctx, `INSERT INTO users(id,issuer,subject,email,role,can_read_payload) VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT(issuer,subject) DO UPDATE SET email=EXCLUDED.email,
 role=CASE WHEN $7 THEN EXCLUDED.role ELSE users.role END,
 can_read_payload=CASE WHEN $7 THEN EXCLUDED.can_read_payload ELSE users.can_read_payload END
RETURNING id,role,can_read_payload`, ID(), issuer, subject, email, role, payload, managed).Scan(&u.ID, &u.Role, &u.CanReadPayload)
	return u, err
}

// UserEmail returns a person's e-mail address as their identity provider last reported it.
func (s *Store) UserEmail(ctx context.Context, id string) (string, error) {
	var email string
	err := s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, id).Scan(&email)
	return email, err
}
