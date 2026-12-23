package store

import "context"

type ImpactGroup struct {
	Count int      `json:"count"`
	Names []string `json:"names"`
}

// ChangeImpact reads the dependency graph in one snapshot. Routes only follow
// a single fallback hop, as in the gateway. Never fetch credentials or prompts.
// Several names are read as one change, such as every provider of one pool.
func (s *Store) ChangeImpact(ctx context.Context, kind string, names ...string) (map[string]ImpactGroup, error) {
	rows, err := s.DB.Query(ctx, `
 WITH targets AS (
   SELECT name FROM model_aliases
   WHERE ($1='provider' AND config->>'provider'=ANY($2)) OR ($1='model' AND name=ANY($2))
 ), backups AS (
   SELECT DISTINCT m.name FROM model_aliases m, jsonb_array_elements(m.config->'fallbacks') f
   WHERE f->>'alias' IN (SELECT name FROM targets)
 ), grants AS (
   SELECT name FROM policies WHERE ($1='policy' AND name=ANY($2)) OR allowed_models && ARRAY(SELECT name FROM targets)
 ), affected_roles AS (
   SELECT name FROM roles WHERE policies && ARRAY(SELECT name FROM grants)
 ), bindings AS (
   SELECT DISTINCT kind,subject FROM role_bindings WHERE role IN (SELECT name FROM affected_roles)
 ), dependencies AS (
   SELECT 'aliases' AS category, name AS label FROM targets WHERE $1='provider'
   UNION ALL SELECT 'backups',name FROM backups
   UNION ALL SELECT 'policies',name FROM grants WHERE $1<>'policy'
   UNION ALL SELECT 'keys',name FROM api_keys
     WHERE revoked_at IS NULL AND prefix<>'sso' AND
     (policy_name IN (SELECT name FROM grants) OR allowed_models && ARRAY(SELECT name FROM targets))
   UNION ALL SELECT 'roles',name FROM affected_roles
   UNION ALL SELECT 'groups',subject FROM bindings WHERE kind='group'
   UNION ALL SELECT 'users',coalesce(nullif(u.email,''),b.subject) FROM bindings b LEFT JOIN users u ON u.id=b.subject WHERE b.kind='user'
   UNION ALL SELECT 'defaultRole',name FROM affected_roles WHERE name=(SELECT value #>> '{}' FROM settings WHERE key='default_role')
   UNION ALL SELECT 'workers',coalesce(w.label,a.label) FROM worker_access a LEFT JOIN workers w ON w.id=a.worker WHERE a.role IN (SELECT name FROM affected_roles)
 ), ranked AS (
   SELECT category,label,row_number() OVER(PARTITION BY category ORDER BY label) AS n FROM dependencies
 )
 SELECT category,count(*),array_agg(label ORDER BY n) FILTER(WHERE n<=10) FROM ranked GROUP BY category`, kind, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ImpactGroup{}
	for rows.Next() {
		var category string
		var group ImpactGroup
		if err := rows.Scan(&category, &group.Count, &group.Names); err != nil {
			return nil, err
		}
		out[category] = group
	}
	return out, rows.Err()
}
