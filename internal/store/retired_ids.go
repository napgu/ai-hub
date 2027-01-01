package store

import "context"

// RetiredUpstreamIDs finds retired instances in a sidecar snapshot. IDs are
// global, and an unknown ID can still be a new, unsynchronized credential.
func (s *Store) RetiredUpstreamIDs(ctx context.Context, ids []string) (map[string]bool, error) {
	retired := make(map[string]bool)
	if len(ids) == 0 {
		return retired, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM upstream_retired_ids WHERE id=ANY($1::text[])`, ids)
	if err != nil {
		return nil, mapDBError("list retired upstream ids", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapDBError("scan retired upstream id", err)
		}
		retired[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError("iterate retired upstream ids", err)
	}
	return retired, nil
}
