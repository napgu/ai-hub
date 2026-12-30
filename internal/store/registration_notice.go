package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// RegistrationNotice describes only the acknowledgements made at signup.
// The HTTP layer also checks the version against the currently published text.
type RegistrationNotice struct {
	Version             string   `json:"version"`
	Documents           []string `json:"documents"`
	RegionConfirmed     bool     `json:"region_confirmed"`
	TermsAccepted       bool     `json:"terms_accepted"`
	PrivacyAcknowledged bool     `json:"privacy_acknowledged"`
}

func (n RegistrationNotice) Complete() bool {
	required := [...]string{"terms", "privacy", "providers", "billing"}
	if n.Version == "" || !n.RegionConfirmed || !n.TermsAccepted || !n.PrivacyAcknowledged || len(n.Documents) != len(required) {
		return false
	}
	for _, document := range required {
		if !slices.Contains(n.Documents, document) {
			return false
		}
	}
	return true
}

func recordRegistrationNoticeTx(ctx context.Context, tx *sql.Tx, userID, method string, n RegistrationNotice) error {
	if !n.Complete() {
		return fmt.Errorf("%w: missing registration acknowledgement", ErrInvalid)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO registration_notices
		(user_id,method,version,documents,region_confirmed,terms_accepted,privacy_acknowledged)
		VALUES ($1,$2,$3,$4::text[],$5,$6,$7)`, userID, method, n.Version, n.Documents,
		n.RegionConfirmed, n.TermsAccepted, n.PrivacyAcknowledged)
	return mapDBError("record registration notice", err)
}
