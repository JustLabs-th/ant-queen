package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const dronesPolicyDraftPrefix = "drones_policy_draft:"
const dronesPolicyReviewPrefix = "drones_policy_review:"

// ValidateDronesPolicy checks values an Owner can save in a Drones policy draft.
func ValidateDronesPolicy(policy CodexPolicy) error {
	if policy.Sandbox == "read-only" && (policy.Network.Enabled || len(policy.WritableRoots) != 0) {
		return fmt.Errorf("read-only Drones policies cannot grant network access or writable roots")
	}
	return policy.validate()
}

// DronesPolicyDrafts reads saved drafts. Drafts are separate from active settings.
type DronesPolicyDraft struct {
	Policy   CodexPolicy `json:"policy"`
	Reviewed bool        `json:"reviewed"`
}

func (s *Store) DronesPolicyDrafts(ctx context.Context) (map[string]DronesPolicyDraft, error) {
	rows, err := s.DB.Query(ctx, `
SELECT draft.key, draft.value, COALESCE(review.value = draft.value, false)
FROM settings AS draft
LEFT JOIN settings AS review ON review.key = $2 || substr(draft.key, length($1) + 1)
WHERE starts_with(draft.key, $1)`, dronesPolicyDraftPrefix, dronesPolicyReviewPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	drafts := make(map[string]DronesPolicyDraft)
	for rows.Next() {
		var key string
		var raw []byte
		var draft DronesPolicyDraft
		if err := rows.Scan(&key, &raw, &draft.Reviewed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &draft.Policy); err != nil {
			return nil, err
		}
		drafts[strings.TrimPrefix(key, dronesPolicyDraftPrefix)] = draft
	}
	return drafts, rows.Err()
}

// SaveDronesPolicyDraft saves a draft and its audit event atomically.
func (s *Store) SaveDronesPolicyDraft(ctx context.Context, scope string, policy CodexPolicy, actor, requestID string) error {
	value, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `
WITH saved AS (
    INSERT INTO settings (key, value) VALUES ($1, $2)
    ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()
    RETURNING key
)
INSERT INTO audit_events(actor, action, target, request_id)
SELECT $3, 'settings.drones_policy_draft', $4, $5 FROM saved
`, dronesPolicyDraftPrefix+scope, value, actor, scope, requestID)
	return err
}

// ConfirmDronesPolicyDraft records the exact saved policy the Owner reviewed.
func (s *Store) ConfirmDronesPolicyDraft(ctx context.Context, scope string, policy CodexPolicy, actor, requestID string) (bool, error) {
	value, err := json.Marshal(policy)
	if err != nil {
		return false, err
	}
	tag, err := s.DB.Exec(ctx, `
WITH reviewed AS (
    SELECT value FROM settings WHERE key = $1 AND value = $2::jsonb FOR UPDATE
), saved AS (
    INSERT INTO settings (key, value) SELECT $3, value FROM reviewed
    ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()
    RETURNING key
)
INSERT INTO audit_events(actor, action, target, request_id)
SELECT $4, 'settings.drones_policy_review', $5, $6 FROM saved
`, dronesPolicyDraftPrefix+scope, value, dronesPolicyReviewPrefix+scope, actor, scope, requestID)
	return tag.RowsAffected() == 1, err
}
