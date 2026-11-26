package store

import "context"

// User is the persisted identity and its gateway permissions.
type User struct {
	ID             string
	Role           string
	CanReadPayload bool
}

// UpsertSSOUser shares provisioning between browser and bearer sign-ins. role and payload are what
// the operator's config grants this person now.
//
// With group-managed permissions (managed) the config is authoritative and rewrites them every time.
// Without, a permission follows the config only while it is still the one the config granted last
// time (granted_role, granted_payload): removing someone from owner_subjects or admin_subjects lowers
// them at their next sign-in or bearer call, and adding them raises them. A permission an Owner has
// changed on the Users page differs from what the config granted, so it stays under the Owner's
// control. A person from before these columns existed has none recorded and is treated as changed by
// hand until their next sign-in records it.
//
// emailVerified is whether the identity provider marked email verified; it is kept with the address.
func (s *Store) UpsertSSOUser(ctx context.Context, issuer, subject, email, role string, payload, managed, emailVerified bool) (User, error) {
	var u User
	err := s.DB.QueryRow(ctx, `INSERT INTO users(id,issuer,subject,email,email_verified,role,can_read_payload,granted_role,granted_payload) VALUES($1,$2,$3,$4,$8,$5,$6,$5,$6)
ON CONFLICT(issuer,subject) DO UPDATE SET email=EXCLUDED.email, email_verified=EXCLUDED.email_verified,
 role=CASE WHEN $7 OR users.role=users.granted_role THEN EXCLUDED.role ELSE users.role END,
 can_read_payload=CASE WHEN $7 OR users.can_read_payload=users.granted_payload THEN EXCLUDED.can_read_payload ELSE users.can_read_payload END,
 granted_role=EXCLUDED.role,
 granted_payload=EXCLUDED.can_read_payload
RETURNING id,role,can_read_payload`, ID(), issuer, subject, email, role, payload, managed, emailVerified).Scan(&u.ID, &u.Role, &u.CanReadPayload)
	return u, err
}

// UserEmail returns a person's e-mail address as their identity provider last reported it, and whether
// the provider marked it verified at that sign-in.
func (s *Store) UserEmail(ctx context.Context, id string) (email string, verified bool, err error) {
	err = s.DB.QueryRow(ctx, `SELECT email,email_verified FROM users WHERE id=$1`, id).Scan(&email, &verified)
	return email, verified, err
}
