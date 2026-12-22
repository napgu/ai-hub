//go:build integration

package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestAlphaSearchPricePostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	initial, err := s.AlphaSearchPrice(ctx)
	if err != nil || initial.USDPerRequest != "0" || initial.Revision != 1 || initial.UpdatedAt.IsZero() {
		t.Fatalf("initial price = %+v, %v", initial, err)
	}
	for _, query := range []string{
		`UPDATE alpha_search_price_settings SET usd_per_request = -1`,
		`UPDATE alpha_search_price_settings SET usd_per_request = 'NaN'`,
		`INSERT INTO alpha_search_price_settings(singleton) VALUES (false)`,
	} {
		if _, err := s.db.ExecContext(ctx, query); err == nil {
			t.Fatalf("constraint accepted %s", query)
		}
	}
	write := AlphaSearchPriceWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "set search price", f.now),
		USDPerRequest:      "0.01900", Revision: 1,
	}
	for _, bad := range []string{"-0.01", "0.0000000000001", "", "NaN"} {
		invalid := write
		invalid.USDPerRequest = bad
		if _, err := s.SetAlphaSearchPrice(ctx, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("price %q accepted: %v", bad, err)
		}
	}
	changed, err := s.SetAlphaSearchPrice(ctx, write)
	if err != nil || changed.USDPerRequest != "0.019" || changed.Revision != 2 || !changed.UpdatedAt.Equal(f.now) {
		t.Fatalf("price change = %+v, %v", changed, err)
	}
	snapshot := func(tx *sql.Tx) error {
		price, err := alphaSearchSetting.snapshot(ctx, tx)
		if err == nil && price != changed.USDPerRequest {
			t.Fatalf("snapshot = %q, want %q", price, changed.USDPerRequest)
		}
		return err
	}
	if err := s.withTx(ctx, nil, snapshot); err != nil {
		t.Fatal(err)
	}
	reset := write
	reset.USDPerRequest = "0"
	if _, err := s.SetAlphaSearchPrice(ctx, reset); !errors.Is(err, ErrConflict) {
		t.Fatalf("operation ID reuse with new price: %v", err)
	}
	reset.BillingWriteParams = billingIntegrationWrite(t, f.actor.ID, "reset price", f.now)
	if _, err := s.SetAlphaSearchPrice(ctx, reset); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	reset.Revision = 2
	free, err := s.SetAlphaSearchPrice(ctx, reset)
	if err != nil || free.USDPerRequest != "0" || free.Revision != 3 {
		t.Fatalf("reset price = %+v, %v", free, err)
	}
	write.USDPerRequest = "0.019"
	if replay, err := s.SetAlphaSearchPrice(ctx, write); err != nil || replay != changed {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	if latest, err := s.AlphaSearchPrice(ctx); err != nil || latest != free {
		t.Fatalf("replay changed setting = %+v, %v", latest, err)
	}
	var entries, events int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM billing_ledger_entries
		WHERE operation_id=$1 AND entry_type='alpha_search_price' AND user_id IS NULL
		AND transaction_snapshot->>'usd_per_request'='0.019'`, write.OperationID).Scan(&entries); err != nil || entries != 1 {
		t.Fatalf("price ledger entries = %d, %v", entries, err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_events
		WHERE event_type='billing.alpha_search_price_updated' AND metadata->>'operation_id'=$1
		AND metadata->'previous'->>'usd_per_request'='0' AND metadata->'current'->>'usd_per_request'='0.019'`,
		write.OperationID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("price audit events = %d, %v", events, err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM alpha_search_price_settings`); err != nil {
		t.Fatal(err)
	}
	if err := s.withTx(ctx, nil, snapshot); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing price must fail admission: %v", err)
	}
}
