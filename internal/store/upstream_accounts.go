package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var upstreamAccountIDPattern = regexp.MustCompile(`^[a-f0-9]{16}$`)
var upstreamMaskedEmailPattern = regexp.MustCompile(`^[A-Za-z0-9]\*{3}@[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
var upstreamDisplayNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func normalizeUpstreamAccountID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if !upstreamAccountIDPattern.MatchString(value) {
		return "", fmt.Errorf("%w: invalid upstream account id", ErrInvalid)
	}
	return value, nil
}

func normalizeUpstreamAccountSnapshot(value UpstreamAccountSnapshot) (UpstreamAccountSnapshot, error) {
	var err error
	value.ID, err = normalizeUpstreamAccountID(value.ID)
	if err != nil || value.ID == "" {
		return UpstreamAccountSnapshot{}, fmt.Errorf("%w: invalid upstream account snapshot id", ErrInvalid)
	}
	value.DisplayName = strings.TrimSpace(value.DisplayName)
	if value.DisplayName != "" && !upstreamDisplayNamePattern.MatchString(value.DisplayName) {
		return UpstreamAccountSnapshot{}, fmt.Errorf("%w: invalid upstream account display name", ErrInvalid)
	}
	value.MaskedEmail = strings.TrimSpace(value.MaskedEmail)
	if !validMaskedEmail(value.MaskedEmail) && !(value.MaskedEmail == "" && value.DisplayName != "") {
		return UpstreamAccountSnapshot{}, fmt.Errorf("%w: upstream email is not masked", ErrInvalid)
	}
	value.Plan = strings.ToLower(strings.TrimSpace(value.Plan))
	switch value.Plan {
	case "", "unknown":
		value.Plan = "unknown"
	case "plus", "chatgpt plus":
		value.Plan = "plus"
	case "pro", "chatgpt pro":
		value.Plan = "pro"
	default:
		return UpstreamAccountSnapshot{}, fmt.Errorf("%w: invalid upstream account plan", ErrInvalid)
	}
	switch strings.ToLower(strings.TrimSpace(value.Status)) {
	case UpstreamAccountStatusAvailable, "active", "enabled":
		value.Status = UpstreamAccountStatusAvailable
	case "", UpstreamAccountStatusUnavailable, "inactive", "disabled":
		value.Status = UpstreamAccountStatusUnavailable
	default:
		return UpstreamAccountSnapshot{}, fmt.Errorf("%w: invalid upstream account status", ErrInvalid)
	}
	return value, nil
}

func validMaskedEmail(value string) bool {
	return len(value) >= 7 && len(value) <= 254 && upstreamMaskedEmailPattern.MatchString(value)
}

func scanUpstreamAccount(row rowScanner) (UpstreamAccount, error) {
	var value UpstreamAccount
	var lastSynced sql.NullTime
	err := row.Scan(&value.ID, &value.DisplayName, &value.MaskedEmail, &value.Plan, &value.Status,
		&lastSynced, &value.CreatedAt, &value.UpdatedAt, &value.AllocationWeight,
		&value.ConcurrentLimit, &value.Alias, &value.AdminSuspended, &value.CredentialKind)
	if lastSynced.Valid {
		value.LastSyncedAt = &lastSynced.Time
	}
	return value, err
}

const upstreamAccountColumns = `id, display_name, masked_email, plan, status,
	last_synced_at, created_at, updated_at, allocation_weight, concurrent_limit, alias, admin_suspended, credential_kind`

// EnsureUpstreamAccount creates a metadata-free placeholder for a recognized,
// opaque tracing ID. Synchronization later replaces its display metadata. It
// never overwrites a previously synchronized account.
func (s *Store) EnsureUpstreamAccount(ctx context.Context, id string, at time.Time) error {
	var err error
	id, err = normalizeUpstreamAccountID(id)
	if err != nil || id == "" {
		return fmt.Errorf("%w: invalid upstream account id", ErrInvalid)
	}
	if at.IsZero() {
		at = s.now().UTC()
	} else {
		at = at.UTC()
	}
	err = s.db.QueryRowContext(ctx, `
		INSERT INTO upstream_accounts
			(id, masked_email, plan, status, created_at, updated_at, provider)
		SELECT $1,'','unknown','unavailable',$2,$2,$3
		WHERE NOT EXISTS (SELECT 1 FROM upstream_retired_ids WHERE id=$1)
		ON CONFLICT (id) DO UPDATE SET id = upstream_accounts.id
		WHERE upstream_accounts.provider = EXCLUDED.provider AND upstream_accounts.credential_removed_at IS NULL
		RETURNING id`, id, at, s.upstreamProviderName()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		ownership, lookupErr := s.UpstreamAccountOwnership(ctx, id)
		if lookupErr != nil {
			return lookupErr
		}
		if ownership.CredentialRemoved {
			return ErrAccountRetired
		}
		return fmt.Errorf("%w: upstream account belongs to another provider", ErrConflict)
	}
	return mapDBError("ensure upstream account", err)
}

// Generic historical completion/replay accepts an existing account's owner.
// Explicit protocol scopes must never attribute usage to a different provider.
func (s *Store) ensureUsageUpstreamAccount(ctx context.Context, id string, at time.Time) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM upstream_accounts WHERE id=$1)`, id).Scan(&exists); err != nil {
		return mapDBError("find usage upstream account", err)
	}
	if exists {
		if s.upstreamProvider != "" {
			var provider string
			if err := s.db.QueryRowContext(ctx, `SELECT provider FROM upstream_accounts WHERE id=$1`, id).Scan(&provider); err != nil {
				return mapDBError("verify usage upstream provider", err)
			}
			if provider != s.upstreamProviderName() {
				return fmt.Errorf("%w: usage account belongs to another provider", ErrConflict)
			}
		}
		return nil
	}
	err := s.EnsureUpstreamAccount(ctx, id, at)
	// A stale trace after physical removal must not re-create the identity or
	// prevent settlement. Completion looks up the row and leaves it unassigned.
	if errors.Is(err, ErrAccountRetired) {
		return nil
	}
	return err
}

// SyncUpstreamAccounts applies one authoritative, non-secret sidecar snapshot.
// Accounts absent from the snapshot are retained and marked unavailable so
// historical attribution and immutable ledger references remain valid.
func (s *Store) SyncUpstreamAccounts(ctx context.Context, accounts []UpstreamAccountSnapshot, at time.Time) error {
	if !s.validUpstreamProvider() {
		return fmt.Errorf("%w: invalid upstream provider", ErrInvalid)
	}
	if at.IsZero() {
		at = s.now().UTC()
	} else {
		at = at.UTC()
	}
	normalized := make([]UpstreamAccountSnapshot, len(accounts))
	seen := make(map[string]struct{}, len(accounts))
	for index, account := range accounts {
		value, err := normalizeUpstreamAccountSnapshot(account)
		if err != nil {
			return err
		}
		if _, exists := seen[value.ID]; exists {
			return fmt.Errorf("%w: duplicate upstream account id", ErrInvalid)
		}
		if value.LastSyncedAt.IsZero() {
			value.LastSyncedAt = at
		} else {
			value.LastSyncedAt = value.LastSyncedAt.UTC()
		}
		seen[value.ID] = struct{}{}
		normalized[index] = value
	}

	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`LOCK TABLE upstream_accounts IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return mapDBError("lock upstream account synchronization", err)
		}
		// While tenants can log in, an account CPA lists but the Gateway has no
		// row for may be a tenant's login that has not registered yet. Only an
		// egress registration creates its row then; synchronization would
		// otherwise turn it into a platform account.
		var marketplaceEnabled bool
		if err := tx.QueryRowContext(ctx, `SELECT `+marketplaceEnabledSQL).Scan(&marketplaceEnabled); err != nil {
			return mapDBError("read marketplace switch", err)
		}
		for _, account := range normalized {
			var provider string
			err := tx.QueryRowContext(ctx, `SELECT provider FROM upstream_accounts WHERE id=$1`, account.ID).Scan(&provider)
			if errors.Is(err, sql.ErrNoRows) {
				if marketplaceEnabled {
					continue
				}
			} else if err != nil {
				return mapDBError("check upstream account provider", err)
			} else if provider != s.upstreamProviderName() {
				return fmt.Errorf("%w: upstream account belongs to another provider", ErrConflict)
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO upstream_accounts
					(id, masked_email, plan, status, last_synced_at, created_at, updated_at, provider, display_name)
				SELECT $1,$2,$3,$4,$5,$6,$6,$7,$8
				WHERE NOT EXISTS (SELECT 1 FROM upstream_retired_ids WHERE id=$1)
				ON CONFLICT (id) DO UPDATE SET
					masked_email = EXCLUDED.masked_email,
					display_name = EXCLUDED.display_name,
					plan = EXCLUDED.plan,
					status = EXCLUDED.status,
					last_synced_at = EXCLUDED.last_synced_at,
					updated_at = EXCLUDED.updated_at
				WHERE upstream_accounts.provider = EXCLUDED.provider AND upstream_accounts.credential_kind = 'oauth'
				  AND upstream_accounts.credential_removed_at IS NULL AND upstream_accounts.updated_at <= EXCLUDED.updated_at`,
				account.ID, account.MaskedEmail, account.Plan, account.Status,
				account.LastSyncedAt, at, s.upstreamProviderName(), account.DisplayName,
			); err != nil {
				return mapDBError("synchronize upstream account", err)
			}
		}
		missingQuery := `
			UPDATE upstream_accounts
			SET status = 'unavailable',
				updated_at = $1
			WHERE updated_at <= $1 AND provider = $2 AND credential_kind = 'oauth' AND credential_removed_at IS NULL`
		missingArgs := []any{at, s.upstreamProviderName()}
		if len(normalized) > 0 {
			placeholders := make([]string, len(normalized))
			for index, account := range normalized {
				missingArgs = append(missingArgs, account.ID)
				placeholders[index] = fmt.Sprintf("$%d", index+3)
			}
			missingQuery += ` AND id NOT IN (` + strings.Join(placeholders, ",") + `)`
		}
		if _, err := tx.ExecContext(ctx, missingQuery, missingArgs...); err != nil {
			return mapDBError("mark missing upstream accounts unavailable", err)
		}
		return nil
	})
}

// ListUpstreamAccounts lists the accounts of the store's owner scope.
func (s *Store) ListUpstreamAccounts(ctx context.Context) ([]UpstreamAccount, error) {
	return s.listOwnedAccounts(ctx, false)
}

// UsageAccounts is for attribution only. It includes physical members and
// historical display metadata, without granting management rights.
func (s *Store) UsageAccounts(ctx context.Context) ([]UpstreamAccount, error) {
	return s.listOwnedAccounts(ctx, true)
}

func (s *Store) listOwnedAccounts(ctx context.Context, includeMembers bool) ([]UpstreamAccount, error) {
	// #nosec G202 -- the column list and accountScopeSQL are fixed SQL over placeholder names; every value is a bound parameter.
	rows, err := s.db.QueryContext(ctx, `SELECT `+upstreamAccountColumns+`
		FROM upstream_accounts WHERE provider = $1 AND ($3 OR combination_id IS NULL) AND `+accountHistoryScopeSQL("", "$2", includeMembers)+`
		ORDER BY CASE status WHEN 'available' THEN 0 ELSE 1 END,
			lower(masked_email), id`, s.upstreamProviderName(), s.upstreamOwnerArg(), includeMembers)
	if err != nil {
		return nil, mapDBError("list upstream accounts", err)
	}
	defer rows.Close()
	result := make([]UpstreamAccount, 0)
	for rows.Next() {
		value, err := scanUpstreamAccount(rows)
		if err != nil {
			return nil, fmt.Errorf("scan upstream account: %w", err)
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate upstream accounts: %w", err)
	}
	return result, nil
}

// AttributeUsageRequest records the final successful service account before
// immutable billing settlement. Missing or malformed IDs degrade to the
// unattributed group; an already-created usage ledger entry cannot diverge.
func (s *Store) AttributeUsageRequest(ctx context.Context, requestID, accountID string) error {
	if strings.TrimSpace(requestID) == "" {
		return fmt.Errorf("%w: empty usage request id", ErrInvalid)
	}
	normalized, err := normalizeUpstreamAccountID(accountID)
	if err != nil {
		normalized = ""
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE usage_requests u
		SET upstream_account_id = (
			SELECT id FROM upstream_accounts WHERE id = $2
		)
		WHERE u.request_id = $1
		  AND (
			NOT EXISTS (
				SELECT 1 FROM billing_ledger_entries l
				WHERE l.request_id = u.request_id AND l.entry_type = 'usage_charge'
			)
			OR u.upstream_account_id IS NOT DISTINCT FROM (
				SELECT id FROM upstream_accounts WHERE id = $2
			)
		  )`, requestID, valueOrNil(normalized))
	if err != nil {
		return mapDBError("attribute usage request", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("attribute usage request rows affected: %w", err)
	}
	if affected == 1 {
		return nil
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM usage_requests WHERE request_id = $1)`, requestID,
	).Scan(&exists); err != nil {
		return mapDBError("check usage request attribution", err)
	}
	if !exists {
		return fmt.Errorf("attribute usage request: %w", ErrNotFound)
	}
	return fmt.Errorf("change settled usage attribution: %w", ErrConflict)
}

// SummarizeUpstreamAccounts returns every known account of the store's owner
// scope, including zero-use accounts, plus (for the platform) a nil-ID row
// when unattributed usage exists. All-history mode
// uses monthly aggregates before LiveFrom so detail retention cannot erase
// request and token attribution. Cost uses the ledger's original prices
// before model and channel multipliers for both platform and tenant accounts.
func (s *Store) SummarizeUpstreamAccounts(ctx context.Context, filter UpstreamAccountSummaryFilter) ([]UpstreamAccountSummary, error) {
	return s.summarizeAccounts(ctx, filter, false)
}

// SummarizeDeletedTenantAccounts is for the Owner's tenant overview only.
// Compute the historical totals for all owners in a single query.
func (s *Store) SummarizeDeletedTenantAccounts(ctx context.Context, at time.Time) ([]UpstreamAccountSummary, error) {
	at = at.UTC()
	return s.summarizeAccounts(ctx, UpstreamAccountSummaryFilter{
		All: true, Until: at, LiveFrom: time.Date(at.Year(), at.Month()-1, 1, 0, 0, 0, 0, time.UTC),
	}, true)
}

func (s *Store) summarizeAccounts(ctx context.Context, filter UpstreamAccountSummaryFilter, deletedTenants bool) ([]UpstreamAccountSummary, error) {
	var usageSource, ledgerTimeClause string
	var args []any
	if filter.All {
		if filter.LiveFrom.IsZero() || filter.Until.IsZero() || !filter.LiveFrom.Before(filter.Until) {
			return nil, fmt.Errorf("%w: invalid all-history upstream account interval", ErrInvalid)
		}
		usageSource = retainedRequestUsageSQL(true)
		args = []any{monthBucket(filter.LiveFrom), filter.LiveFrom, filter.Until}
		ledgerTimeClause = `usage_at < $3 AND usage_until <= $3`
	} else {
		if filter.From.IsZero() || filter.Until.IsZero() || !filter.From.Before(filter.Until) {
			return nil, fmt.Errorf("%w: invalid bounded upstream account interval", ErrInvalid)
		}
		usageSource = retainedRequestUsageSQL(false)
		args = []any{filter.From, filter.Until}
		ledgerTimeClause = `usage_at >= $1
			AND usage_at < $2 AND usage_until <= $2`
	}
	providerClause := `a.owner_user_id IS NOT NULL AND a.credential_removed_at IS NOT NULL AND a.credential_kind IN ('oauth','supplier') AND upstream_account_has_history(a.id)`
	if !deletedTenants {
		args = append(args, s.upstreamProviderName(), s.upstreamOwnerArg())
		providerArg := fmt.Sprintf("$%d", len(args)-1)
		ownerArg := fmt.Sprintf("$%d", len(args))
		// Unattributed historical usage belongs only to the platform's Codex bucket.
		providerClause = `(a.provider = ` + providerArg + ` AND ` + accountHistoryScopeSQL("a", ownerArg, filter.IncludeDeleted) + `) OR (d.upstream_account_id IS NULL AND ` +
			providerArg + ` = 'codex' AND ` + ownerArg + `::uuid IS NULL)`
	}
	// #nosec G202 -- SQL fragments are fixed; interval and provider values are bound parameters.
	query := `WITH usage_source AS (` + usageSource + `), usage_totals AS (
		SELECT upstream_account_id, sum(request_count)::bigint request_count,
			sum(error_count)::bigint error_count, sum(input_tokens)::bigint input_tokens,
			sum(cached_input_tokens)::bigint cached_input_tokens,
			sum(cache_write_tokens)::bigint cache_write_tokens,
			sum(cache_write_5m_tokens)::bigint cache_write_5m_tokens, sum(cache_write_1h_tokens)::bigint cache_write_1h_tokens,
			sum(output_tokens)::bigint output_tokens,
			sum(reasoning_tokens)::bigint reasoning_tokens
		FROM usage_source GROUP BY upstream_account_id
	), ledger_totals AS (
		SELECT upstream_account_id, sum(request_count)::bigint request_count, sum(ledger_tokens)::bigint ledger_tokens,
			COALESCE(sum(original_cost_usd), 0::numeric)::text equivalent_cost_usd
		FROM (` + retainedUsageCharges + `) l
		WHERE ` + ledgerTimeClause + `
		GROUP BY upstream_account_id
	), dimensions AS (
		SELECT id AS upstream_account_id FROM upstream_accounts
		UNION SELECT upstream_account_id FROM usage_totals
		UNION SELECT upstream_account_id FROM ledger_totals
	)
	SELECT d.upstream_account_id, COALESCE(a.display_name, ''), COALESCE(a.alias, ''), COALESCE(a.masked_email, ''),
		COALESCE(a.plan, 'unknown'), COALESCE(a.status, 'unattributed'), COALESCE(a.credential_kind, ''),COALESCE(a.combination_id,''),COALESCE(a.routing_revision,0),
		COALESCE(a.concurrent_limit, 1), a.last_synced_at, a.credential_removed_at,
		COALESCE(u.request_count, CASE WHEN a.credential_removed_at IS NOT NULL THEN l.request_count END, 0),
		COALESCE(u.error_count, 0),
		COALESCE(u.input_tokens, 0), COALESCE(u.cached_input_tokens, 0),
		COALESCE(u.cache_write_tokens, 0), COALESCE(u.cache_write_5m_tokens, 0), COALESCE(u.cache_write_1h_tokens, 0), COALESCE(u.output_tokens, 0),
		COALESCE(u.reasoning_tokens, 0), COALESCE(l.equivalent_cost_usd, '0'),
		CASE WHEN a.credential_removed_at IS NOT NULL AND u.request_count IS NULL THEN l.ledger_tokens END,
		CASE WHEN a.credential_removed_at IS NOT NULL AND u.request_count IS NULL AND l.request_count IS NULL
			THEN (SELECT sum(s.charged_usd)::text FROM (
				SELECT usage_at,usage_at+interval '24 hours' usage_until,charged_usd FROM retention_seller_usage_daily
				WHERE upstream_account_id=a.id AND seller_user_id=a.owner_user_id AND subscription_id IS NULL
			) s WHERE ` + ledgerTimeClause + `) END
	FROM dimensions d
	LEFT JOIN upstream_accounts a ON a.id = d.upstream_account_id
	LEFT JOIN usage_totals u ON u.upstream_account_id IS NOT DISTINCT FROM d.upstream_account_id
	LEFT JOIN ledger_totals l ON l.upstream_account_id IS NOT DISTINCT FROM d.upstream_account_id
	WHERE ` + providerClause + `
	ORDER BY d.upstream_account_id IS NULL,
		CASE COALESCE(a.status, 'unattributed') WHEN 'available' THEN 0 ELSE 1 END,
		lower(COALESCE(a.masked_email, '')), d.upstream_account_id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapDBError("summarize upstream accounts", err)
	}
	defer rows.Close()
	result := make([]UpstreamAccountSummary, 0)
	for rows.Next() {
		var value UpstreamAccountSummary
		var accountID sql.NullString
		var lastSynced sql.NullTime
		if err := rows.Scan(&accountID, &value.DisplayName, &value.Alias, &value.MaskedEmail, &value.Plan, &value.Status, &value.CredentialKind, &value.CombinationID, &value.RoutingRevision,
			&value.ConcurrentLimit, &lastSynced, &value.DeletedAt, &value.RequestCount, &value.ErrorCount, &value.InputTokens,
			&value.CachedInputTokens, &value.CacheWriteTokens, &value.CacheWrite5mTokens, &value.CacheWrite1hTokens, &value.OutputTokens,
			&value.ReasoningTokens, &value.EquivalentCostUSD, &value.BillingOnlyTokens, &value.SellerChargedUSD); err != nil {
			return nil, fmt.Errorf("scan upstream account summary: %w", err)
		}
		value.AccountID = nullableString(accountID)
		if lastSynced.Valid {
			value.LastSyncedAt = &lastSynced.Time
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate upstream account summaries: %w", err)
	}
	return result, nil
}
