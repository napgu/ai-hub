package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/wsw/codex-gateway/internal/cpaprotocol"
	"github.com/wsw/codex-gateway/internal/feature"
)

type SupplierMember struct {
	ID       string        `json:"id"`
	Revision int64         `json:"revision"`
	Rule     *feature.Rule `json:"rule,omitempty"`
}

func (m *SupplierMember) UnmarshalJSON(raw []byte) error {
	fields, err := cpaprotocol.Object(raw)
	if err != nil {
		return err
	}
	for name, value := range fields {
		if (name != "id" && name != "revision" && name != "rule") || string(value) == "null" {
			return ErrInvalid
		}
	}
	type wire SupplierMember
	return json.Unmarshal(raw, (*wire)(m))
}

type SupplierCombination struct {
	ID         string           `json:"id,omitempty"`
	Name       string           `json:"name"`
	Revision   int64            `json:"revision,omitempty"`
	AccessMode string           `json:"access_mode,omitempty"`
	Members    []SupplierMember `json:"members"`
}

type SupplierOverlapError struct {
	First, Second         string
	FirstRule, SecondRule int
	Facts                 feature.Facts
	Model                 string
}

func (e *SupplierOverlapError) Error() string { return "supplier routing rules overlap" }
func (e *SupplierOverlapError) Unwrap() error { return ErrConflict }

// Validate the declared rule domains, never a sample of recent traffic or
// mutable model discovery results. Every pair must be disjoint.
func checkMemberRules(provider string, members []SupplierMember) error {
	for i, a := range members {
		for _, b := range members[:i] {
			if facts, ok := feature.Overlap(provider, *b.Rule, *a.Rule); ok {
				left, right, model := feature.OverlapSources(*b.Rule, *a.Rule, facts)
				return &SupplierOverlapError{First: b.ID, Second: a.ID, FirstRule: left, SecondRule: right, Facts: facts, Model: model}
			}
		}
	}
	return nil
}

var ErrCombinationMemberUnavailable = errors.New("unavailable combination member")

func (s *Store) SaveSupplierCombination(ctx context.Context, input SupplierCombination, preview, dissolve bool, actor EgressActor) (SupplierCombination, error) {
	provider := s.upstreamProviderName()
	create := input.ID == ""
	if actor.UserID == "" || !s.validUpstreamProvider() || (!create && (!upstreamAccountIDPattern.MatchString(input.ID) || input.Revision < 1)) || (create && (dissolve || input.Revision != 0)) {
		return SupplierCombination{}, ErrInvalid
	}
	if dissolve {
		if len(input.Members) > 0 {
			return SupplierCombination{}, ErrInvalid
		}
	} else {
		name, err := NormalizeUpstreamAccountAlias(input.Name)
		if err != nil || name == "" || len(input.Members) < 2 || len(input.Members) > MaxUpstreamAllocationCandidates {
			return SupplierCombination{}, ErrInvalid
		}
		input.Name = name
	}
	if create {
		if input.AccessMode == "" {
			input.AccessMode = "exclusive"
		}
		if s.upstreamOwner != "" {
			input.AccessMode = "shared"
		}
		if input.AccessMode != "exclusive" && input.AccessMode != "shared" {
			return SupplierCombination{}, ErrInvalid
		}
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return SupplierCombination{}, err
		}
		input.ID = hex.EncodeToString(raw[:])
	} else if input.AccessMode != "" {
		return SupplierCombination{}, ErrInvalid
	}

	members := slices.Clone(input.Members)
	expected := make(map[string]int, len(members))
	ids := make([]string, 0, len(members))
	for i, m := range members {
		if _, duplicate := expected[m.ID]; duplicate || !upstreamAccountIDPattern.MatchString(m.ID) || m.Revision < 1 || m.Rule != nil && m.Rule.Validate(provider) != nil {
			return SupplierCombination{}, ErrInvalid
		}
		expected[m.ID] = i
		ids = append(ids, m.ID)
	}
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if !create {
			var current int64
			// #nosec G202 -- fixed scope predicate.
			if err := tx.QueryRowContext(ctx, `SELECT routing_revision FROM upstream_accounts
     WHERE id=$1 AND provider=$2 AND credential_kind='combination' AND credential_removed_at IS NULL
     AND NOT admin_suspended AND `+accountScopeSQL("", "$3")+` FOR UPDATE`, input.ID, provider, s.upstreamOwnerArg()).Scan(&current); err != nil {
				return mapDBError("lock combination", err)
			}
			if current != input.Revision {
				return ErrConflict
			}
		}
		// Lock outgoing and incoming members together in a deterministic order.
		// #nosec G202 -- IDs and owner are parameters.
		rows, err := tx.QueryContext(ctx, `SELECT a.id,COALESCE(a.combination_id,''),m.revision,m.feature_rule,a.status='available',a.admin_suspended
   FROM upstream_accounts a JOIN model_suppliers m ON m.account_id=a.id
   WHERE a.provider=$1 AND a.credential_kind='supplier' AND a.credential_removed_at IS NULL
    AND (a.id=ANY($2::text[]) OR a.combination_id=$3) AND `+accountScopeSQL("a", "$4")+`
   ORDER BY a.id FOR UPDATE OF a,m`, provider, ids, input.ID, s.upstreamOwnerArg())
		if err != nil {
			return mapDBError("lock combination members", err)
		}
		defer rows.Close()
		var outgoing, incoming []string
		var matched int
		for rows.Next() {
			var id, parent string
			var rev int64
			var raw []byte
			var enabled, suspended bool
			if err := rows.Scan(&id, &parent, &rev, &raw, &enabled, &suspended); err != nil {
				return err
			}
			index, keep := expected[id]
			if !keep {
				outgoing = append(outgoing, id)
				continue
			}
			if parent != "" && parent != input.ID || rev != members[index].Revision {
				return ErrConflict
			}
			if suspended || !enabled {
				return ErrCombinationMemberUnavailable
			}
			if parent == "" {
				incoming = append(incoming, id)
			}
			if members[index].Rule == nil {
				var rule feature.Rule
				if json.Unmarshal(raw, &rule) != nil || rule.Validate(provider) != nil {
					return ErrInvalid
				}
				members[index].Rule = &rule
			}
			matched++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if matched != len(members) {
			return ErrNotFound
		}
		if err := checkMemberRules(provider, members); err != nil {
			return err
		}
		if preview {
			return nil
		}

		if create {
			if _, err := tx.ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,owner_user_id,alias,status,credential_kind,access_mode,concurrent_limit)
     VALUES($1,$2,$3,$4,'available','combination',$5,$6)`, input.ID, provider, s.upstreamOwnerArg(), input.Name, input.AccessMode, modelSupplierDefaultConcurrentLimit); err != nil {
				return mapDBError("create combination", err)
			}
			if input.AccessMode == "exclusive" {
				if _, err := tx.ExecContext(ctx, `INSERT INTO upstream_account_users(upstream_account_id,user_id) VALUES($1,$2)`, input.ID, actor.UserID); err != nil {
					return mapDBError("initialize combination access", err)
				}
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE upstream_accounts SET alias=CASE WHEN $2 THEN alias ELSE $3 END,
     status=CASE WHEN $2 THEN 'unavailable' ELSE status END,
     credential_removed_at=CASE WHEN $2 THEN now() END, routing_revision=routing_revision+1,updated_at=now() WHERE id=$1`, input.ID, dissolve, input.Name); err != nil {
				return mapDBError("update combination", err)
			}
		}
		reset := slices.Clone(incoming)
		if dissolve {
			reset = append(reset, input.ID)
		}
		if len(reset) > 0 {
			if err := clearSupplierAccess(ctx, tx, reset); err != nil {
				return err
			}
		}
		if len(outgoing) > 0 {
			// Disabled strict rules still protect matching requests. Never widen
			// their audience by detaching into the shared platform pool.
			if _, err := tx.ExecContext(ctx, `UPDATE upstream_accounts SET combination_id=NULL,status='unavailable',
				access_mode=CASE WHEN owner_user_id IS NULL THEN 'exclusive' ELSE 'shared' END,
				updated_at=now() WHERE id=ANY($1::text[])`, outgoing); err != nil {
				return mapDBError("detach members", err)
			}
			if s.upstreamOwner == "" {
				if _, err := tx.ExecContext(ctx, `INSERT INTO upstream_account_users(upstream_account_id,user_id)
					SELECT id,$2::uuid FROM upstream_accounts WHERE id=ANY($1::text[])`, outgoing, actor.UserID); err != nil {
					return mapDBError("restrict detached platform members", err)
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE model_suppliers SET revision=revision+1 WHERE account_id=ANY($1::text[])`, outgoing); err != nil {
				return mapDBError("invalidate member revisions", err)
			}
		}
		if len(incoming) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE upstream_accounts SET combination_id=$1,access_mode='shared',updated_at=now() WHERE id=ANY($2::text[])`, input.ID, incoming); err != nil {
				return mapDBError("attach members", err)
			}
		}
		for _, m := range input.Members {
			if m.Rule == nil && !slices.Contains(incoming, m.ID) {
				continue
			}
			var value any
			if m.Rule != nil {
				raw, err := json.Marshal(m.Rule)
				if err != nil {
					return err
				}
				value = string(raw)
				if err := auditSupplierRule(ctx, tx, actor, provider, m.ID, m.Revision+1, *m.Rule); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE model_suppliers SET revision=revision+1,feature_rule=COALESCE($2::jsonb,feature_rule) WHERE account_id=$1`, m.ID, value); err != nil {
				return mapDBError("update member rules", err)
			}
		}
		input.Revision++
		metadata, err := marshalSafeMetadata(map[string]any{"provider": provider, "revision": input.Revision, "members": ids, "dissolved": dissolve, "access_mode": input.AccessMode})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_events(occurred_at,actor_user_id,actor_session_id,event_type,severity,success,source_ip,subject_type,subject_id,request_id,metadata)
    VALUES(now(),$1::uuid,$2::uuid,'upstream_account.combination_changed','info',true,$3::inet,'upstream_account',$4,$5,$6::jsonb)`, actor.UserID, valueOrNil(actor.SessionID), valueOrNil(actor.SourceIP), input.ID, valueOrNil(actor.RequestID), metadata)
		return mapDBError("audit combination", err)
	})
	return input, err
}

// Never inherit a member's grants, or resurrect them on dissolution. Invalidate
// open plan and channel editors when their saved selection changes.
func clearSupplierAccess(ctx context.Context, tx *sql.Tx, ids []string) error {
	for _, statement := range []string{
		`DELETE FROM upstream_account_users WHERE upstream_account_id=ANY($1::text[])`,
		`DELETE FROM group_upstream_accounts WHERE upstream_account_id=ANY($1::text[])`,
		`DELETE FROM user_upstream_access_accounts WHERE upstream_account_id=ANY($1::text[])`,
		`WITH changed AS (DELETE FROM billing_channel_accounts WHERE account_id=ANY($1::text[]) RETURNING channel_id)
   UPDATE billing_channels SET revision=revision+1 WHERE id IN (SELECT channel_id FROM changed)`,
		`WITH changed AS (DELETE FROM billing_plan_provider_accounts WHERE account_id=ANY($1::text[]) RETURNING plan_id)
   UPDATE billing_plan_provider_scopes SET revision=revision+1,updated_at=now() WHERE plan_id IN (SELECT plan_id FROM changed)`,
	} {
		if _, err := tx.ExecContext(ctx, statement, ids); err != nil {
			return mapDBError("clear standalone account grants", err)
		}
	}
	return nil
}

// Lock the logical parent first, just as SaveSupplierCombination does.
// Replacing rules independently on different members must serialize.
func (s *Store) lockSupplierParent(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var parent string
	// #nosec G202 -- fixed owner-scope predicate.
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(combination_id,'') FROM upstream_accounts
   WHERE id=$1 AND provider=$2 AND credential_kind='supplier' AND credential_removed_at IS NULL AND `+accountScopeSQL("", "$3"), id, s.upstreamProviderName(), s.upstreamOwnerArg()).Scan(&parent)
	if err != nil {
		return "", mapDBError("find supplier parent", err)
	}
	if parent != "" {
		var rev int64
		if err := tx.QueryRowContext(ctx, `UPDATE upstream_accounts SET routing_revision=routing_revision+1 WHERE id=$1 AND credential_kind='combination' AND credential_removed_at IS NULL RETURNING routing_revision`, parent).Scan(&rev); err != nil {
			return "", mapDBError("lock supplier parent", err)
		}
	}
	return parent, nil
}

func validateSavedMembers(ctx context.Context, tx *sql.Tx, provider, parent string) error {
	if parent == "" {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.account_id,m.feature_rule FROM model_suppliers m JOIN upstream_accounts a ON a.id=m.account_id WHERE a.combination_id=$1 ORDER BY m.account_id`, parent)
	if err != nil {
		return mapDBError("read member rules", err)
	}
	defer rows.Close()
	var members []SupplierMember
	for rows.Next() {
		var m SupplierMember
		var raw []byte
		if err := rows.Scan(&m.ID, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &m.Rule); err != nil || m.Rule == nil || m.Rule.Validate(provider) != nil {
			return fmt.Errorf("%w: unreadable combination rule", ErrInvalid)
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(members) < 2 {
		return ErrConflict
	}
	return checkMemberRules(provider, members)
}
