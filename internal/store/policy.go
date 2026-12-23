package store

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNoPolicy means an authenticated SSO identity matches no policy.
var ErrNoPolicy = errors.New("no access policy")

// ErrRevoked means the identity's key was revoked by an administrator.
var ErrRevoked = errors.New("identity revoked")

type Policy struct {
	Name        string   `json:"name"`
	Models      []string `json:"allowed_models"`
	RPM         int      `json:"rpm"`
	Concurrency int      `json:"concurrency"`
	Budget      int64    `json:"monthly_budget_microusd"`
	// Connectors the matching identities may call through /v1/mcp.
	Connectors []string `json:"allowed_connectors"`
}

func (s *Store) Policies(ctx context.Context) ([]Policy, error) {
	rows, e := s.DB.Query(ctx, `SELECT name,allowed_models,rpm,concurrency,monthly_budget_microusd,allowed_connectors FROM policies ORDER BY name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Policy{}
	for rows.Next() {
		var p Policy
		if e = rows.Scan(&p.Name, &p.Models, &p.RPM, &p.Concurrency, &p.Budget, &p.Connectors); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PutPolicy(ctx context.Context, p Policy) error {
	if p.Connectors == nil {
		p.Connectors = []string{}
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, `INSERT INTO policies(name,allowed_models,rpm,concurrency,monthly_budget_microusd,allowed_connectors) VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT(name) DO UPDATE SET allowed_models=EXCLUDED.allowed_models,rpm=EXCLUDED.rpm,concurrency=EXCLUDED.concurrency,monthly_budget_microusd=EXCLUDED.monthly_budget_microusd,allowed_connectors=EXCLUDED.allowed_connectors,updated_at=now()`,
		p.Name, p.Models, p.RPM, p.Concurrency, p.Budget, p.Connectors)
	if e != nil {
		return e
	}
	// Reserve reads the key row. Keep its limits consistent with the policy at commit.
	_, e = tx.Exec(ctx, `UPDATE api_keys SET allowed_models=$2,rpm=$3,concurrency=$4,monthly_budget_microusd=$5,allowed_connectors=$6
WHERE policy_name=$1 AND revoked_at IS NULL`, p.Name, p.Models, p.RPM, p.Concurrency, p.Budget, p.Connectors)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}

func (s *Store) DeletePolicy(ctx context.Context, name string) error {
	t, e := s.DB.Exec(ctx, `DELETE FROM policies WHERE name=$1`, name)
	var pgErr *pgconn.PgError
	if errors.As(e, &pgErr) && pgErr.Code == "23503" {
		return ErrInUse
	}
	if e == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	if e == nil {
		// A role that named the policy no longer gives it.
		_, e = s.DB.Exec(ctx, `UPDATE roles SET policies = array_remove(policies, $1) WHERE $1 = ANY(policies)`, name)
	}
	return e
}

// MergePolicies combines matching policies, most permissive first: union of
// models and connectors, highest rate and concurrency, and unlimited budget (0)
// if any policy is unlimited.
func MergePolicies(ps []Policy) (Policy, error) {
	if len(ps) == 0 {
		return Policy{}, ErrNoPolicy
	}
	out := Policy{Budget: ps[0].Budget, Connectors: []string{}}
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, p.Name)
		for _, m := range p.Models {
			if !slices.Contains(out.Models, m) {
				out.Models = append(out.Models, m)
			}
		}
		for _, c := range p.Connectors {
			if !slices.Contains(out.Connectors, c) {
				out.Connectors = append(out.Connectors, c)
			}
		}
		out.RPM = max(out.RPM, p.RPM)
		out.Concurrency = max(out.Concurrency, p.Concurrency)
		if p.Budget == 0 || out.Budget == 0 {
			out.Budget = 0
		} else {
			out.Budget = max(out.Budget, p.Budget)
		}
	}
	slices.Sort(out.Models)
	slices.Sort(out.Connectors)
	out.Name = strings.Join(names, "+")
	return out, nil
}

// ResolvePolicy returns the merged policy for the given policy names. A person's names come from their roles
// (Store.ResolveAccess); service clients use "client:<azp>".
func (s *Store) ResolvePolicy(ctx context.Context, names []string) (Policy, error) {
	if len(names) == 0 {
		return Policy{}, ErrNoPolicy
	}
	rows, e := s.DB.Query(ctx, `SELECT name,allowed_models,rpm,concurrency,monthly_budget_microusd,allowed_connectors FROM policies WHERE name=ANY($1)`, names)
	if e != nil {
		return Policy{}, e
	}
	defer rows.Close()
	var ps []Policy
	for rows.Next() {
		var p Policy
		if e = rows.Scan(&p.Name, &p.Models, &p.RPM, &p.Concurrency, &p.Budget, &p.Connectors); e != nil {
			return Policy{}, e
		}
		ps = append(ps, p)
	}
	if e = rows.Err(); e != nil {
		return Policy{}, e
	}
	return MergePolicies(ps)
}

// IdentityKey returns the accounting key for an SSO identity, creating it on first use and
// refreshing its limits from the effective policy. The row has a random token hash nobody
// knows, so it can never authenticate as an API key; an administrator can still revoke it.
func (s *Store) IdentityKey(ctx context.Context, id, name string, owner *string, p Policy) (Key, error) {
	unusable := Hash("sso-unusable:" + ID() + ID())
	k, e := scanKey(s.DB.QueryRow(ctx, `INSERT INTO api_keys(id,name,prefix,token_hash,allowed_models,rpm,concurrency,monthly_budget_microusd,owner_user_id,allowed_connectors) VALUES($1,$2,'sso',$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT(id) DO UPDATE SET name=EXCLUDED.name,allowed_models=EXCLUDED.allowed_models,allowed_connectors=EXCLUDED.allowed_connectors,rpm=EXCLUDED.rpm,concurrency=EXCLUDED.concurrency,monthly_budget_microusd=EXCLUDED.monthly_budget_microusd,owner_user_id=EXCLUDED.owner_user_id
RETURNING `+keyColumns, id, name, unusable, p.Models, p.RPM, p.Concurrency, p.Budget, owner, connectorsOrEmpty(p.Connectors)))
	if e != nil {
		return Key{}, e
	}
	if k.RevokedAt != nil {
		return Key{}, ErrRevoked
	}
	return k, nil
}

func connectorsOrEmpty(c []string) []string {
	if c == nil {
		return []string{}
	}
	return c
}
