package store

import "context"

// OAuthRoutingProviders lets catalog requests skip per-provider account
// discovery entirely when no OAuth rules have been configured.
func (s *Store) OAuthRoutingProviders(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT provider FROM upstream_accounts
		WHERE credential_kind='oauth' AND credential_removed_at IS NULL AND oauth_rule <> '{}'::jsonb`)
	if err != nil {
		return nil, mapDBError("list OAuth routing providers", err)
	}
	defer rows.Close()
	providers := make(map[string]bool)
	for rows.Next() {
		var provider string
		if err := rows.Scan(&provider); err != nil {
			return nil, err
		}
		providers[provider] = true
	}
	return providers, rows.Err()
}
