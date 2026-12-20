package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// BillingUserDirectoryEntry is the read-only projection used by Owner user pickers.
type BillingUserDirectoryEntry struct {
	UserID      string   `json:"id"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Role        string   `json:"role"`
	Status      string   `json:"status"`
	BalanceUSD  string   `json:"cash_balance_usd"`
	GroupID     *string  `json:"group_id"`
	GroupIDs    []string `json:"group_ids"`
}

// ListBillingUserDirectory reads a single snapshot without locking accounts or
// advancing billing periods. Match userBillingGroupsTx by using the legacy group
// only when there are no memberships, then discarding archived groups.
func (s *Store) ListBillingUserDirectory(ctx context.Context) ([]BillingUserDirectoryEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.username, u.display_name, u.role, u.status, a.balance_usd::text,
			COALESCE(json_agg(g.id ORDER BY m.priority, g.id) FILTER (WHERE g.id IS NOT NULL), '[]')
		FROM users u
		JOIN billing_accounts a ON a.user_id = u.id
		LEFT JOIN group_memberships m ON m.user_id = u.id
		LEFT JOIN user_groups g ON g.id = COALESCE(m.group_id, a.group_id) AND g.archived_at IS NULL
		WHERE u.status <> 'pending'
		GROUP BY u.id, a.user_id
		ORDER BY lower(u.username), u.id`)
	if err != nil {
		return nil, mapDBError("list billing user directory", err)
	}
	defer rows.Close()
	users := make([]BillingUserDirectoryEntry, 0)
	for rows.Next() {
		var user BillingUserDirectoryEntry
		var groups []byte
		if err := rows.Scan(&user.UserID, &user.Username, &user.DisplayName, &user.Role, &user.Status,
			&user.BalanceUSD, &groups); err != nil {
			return nil, fmt.Errorf("scan billing user directory: %w", err)
		}
		if err := json.Unmarshal(groups, &user.GroupIDs); err != nil {
			return nil, fmt.Errorf("decode billing user groups: %w", err)
		}
		if len(user.GroupIDs) > 0 {
			user.GroupID = &user.GroupIDs[0]
		}
		users = append(users, user)
	}
	return users, rows.Err()
}
