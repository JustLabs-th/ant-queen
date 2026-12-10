package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const dronesPolicyReleaseKey = "drones_policy_release"

var ErrDronesPolicyReviewChanged = errors.New("Drones policy drafts changed or still need review")

// DronesPolicyRelease is a published snapshot of the company and role policies.
type DronesPolicyRelease struct {
	Company  CodexPolicy             `json:"company"`
	Roles    map[string]*CodexPolicy `json:"roles"`
	Decision string                  `json:"decision"`
}

func (p DronesPolicyRelease) resolve(access *RoleAccess) (CodexPolicy, error) {
	if access == nil {
		return p.Company, p.Company.validate()
	}
	if len(access.ToolRoles) == 0 {
		// Without a tool set a person may read and talk, nothing more.
		return RestrictCodexPolicy(p.Company, lockedCodexPolicy(p.Company.Approvals))
	}
	if missing := p.Unpublished(access.ToolRoles); len(missing) > 0 {
		return CodexPolicy{}, fmt.Errorf("role %q gives tools but has no published Drones policy", missing[0])
	}
	grants := make([]CodexPolicy, 0, len(access.ToolRoles))
	for _, name := range access.ToolRoles {
		grants = append(grants, *p.Roles[name])
	}
	return ResolveCodexPolicy(p.Company, grants)
}

// Unpublished lists the roles that give tools now but had no tool set, or did not exist, when the release was
// published. The release grants them nothing until an Owner publishes again.
func (p DronesPolicyRelease) Unpublished(toolRoles []string) []string {
	missing := []string{}
	for _, name := range toolRoles {
		if p.Roles[name] == nil {
			missing = append(missing, name)
		}
	}
	return missing
}

// PublishDronesPolicy confirms the submitted snapshot still matches the saved reviews.
func (s *Store) PublishDronesPolicy(ctx context.Context, expected map[string]CodexPolicy, decision, actor, requestID string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `SELECT name, tool_set IS NOT NULL FROM roles ORDER BY name FOR SHARE`)
	if err != nil {
		return err
	}
	scopes := []string{"company"}
	release := DronesPolicyRelease{Roles: make(map[string]*CodexPolicy), Decision: decision}
	for rows.Next() {
		var role string
		var hasToolSet bool
		if err := rows.Scan(&role, &hasToolSet); err != nil {
			rows.Close()
			return err
		}
		release.Roles[role] = nil
		if hasToolSet {
			scopes = append(scopes, "role:"+role)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != len(scopes) {
		return ErrDronesPolicyReviewChanged
	}
	for _, scope := range scopes {
		policy, ok := expected[scope]
		if !ok {
			return ErrDronesPolicyReviewChanged
		}
		if err := policy.validate(); err != nil {
			return err
		}
		raw, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		var locked string
		err = tx.QueryRow(ctx, `
SELECT draft.key FROM settings AS draft
JOIN settings AS review ON review.key = $2 AND review.value = draft.value
WHERE draft.key = $1 AND draft.value = $3::jsonb FOR UPDATE OF draft, review`,
			dronesPolicyDraftPrefix+scope, dronesPolicyReviewPrefix+scope, raw).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDronesPolicyReviewChanged
		}
		if err != nil {
			return err
		}
		if scope == "company" {
			release.Company = policy
			continue
		}
		if _, err := RestrictCodexPolicy(release.Company, policy); err != nil {
			return fmt.Errorf("%w: %s conflicts with company policy: %v", ErrDronesPolicyReviewChanged, scope, err)
		}
		release.Roles[scope[len("role:"):]] = &policy
	}
	raw, err := json.Marshal(release)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO settings(key, value) VALUES($1, $2)
ON CONFLICT(key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, dronesPolicyReleaseKey, raw); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_events(actor, action, target, request_id)
VALUES($1, 'settings.drones_policy_activate', $2, $3)`, actor, decision, requestID); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.settings.mu.Lock()
	s.settings.at = time.Time{}
	s.settings.mu.Unlock()
	return nil
}
