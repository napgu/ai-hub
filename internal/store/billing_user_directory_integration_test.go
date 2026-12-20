//go:build integration

package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestBillingUserDirectoryPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := informationIntegrationStore(t, ctx)
	now := time.Now().UTC()
	owner := globalUsageIntegrationUser(t, ctx, s, "Zed", UserRoleOwner)
	legacy := globalUsageIntegrationUser(t, ctx, s, "legacy", UserRoleMember)
	member := globalUsageIntegrationUser(t, ctx, s, "Alice", UserRoleMember)
	pending := globalUsageIntegrationUser(t, ctx, s, "pending", UserRoleMember)
	if err := s.DisableUser(ctx, legacy.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx, `UPDATE users SET status='pending' WHERE id=$1`, pending.ID); err != nil {
		t.Fatal(err)
	}

	createGroup := func(name string) string {
		t.Helper()
		group, err := s.PutGroup(ctx, PutGroupParams{
			BillingWriteParams: billingIntegrationWrite(t, owner.ID, "directory fixture", now),
			Name:               name, LimitUSD: "10", Period: "day",
		})
		if err != nil {
			t.Fatal(err)
		}
		return group.ID
	}
	// Give the larger UUID higher priority so ordering by ID alone cannot pass.
	a, b := createGroup("Group A"), createGroup("Group B")
	first, second := max(a, b), min(a, b)
	archived := createGroup("Archived")
	if _, err := s.DB().ExecContext(ctx, `UPDATE user_groups SET archived_at=now() WHERE id=$1`, archived); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx, `INSERT INTO group_memberships(user_id,group_id,priority)
		VALUES ($1,$2,90), ($1,$3,10), ($1,$4,1)`, member.ID, second, first, archived); err != nil {
		t.Fatal(err)
	}
	// Only the user without memberships should use the legacy mirror.
	mirror := createGroup("Legacy")
	if _, err := s.DB().ExecContext(ctx, `UPDATE billing_accounts SET group_id=$1 WHERE user_id IN ($2,$3)`, mirror, member.ID, legacy.ID); err != nil {
		t.Fatal(err)
	}
	const balance = "123456789.123456789012"
	if _, err := s.DB().ExecContext(ctx, `UPDATE billing_accounts SET balance_usd=$1 WHERE user_id=$2`, balance, member.ID); err != nil {
		t.Fatal(err)
	}

	// Reading the directory must not wait for an ongoing billing transaction.
	tx, err := s.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := lockBillingAccountTx(ctx, tx, member.ID); err != nil {
		t.Fatal(err)
	}
	if err := lockGroupTx(ctx, tx, first); err != nil {
		t.Fatal(err)
	}
	readCtx, cancelRead := context.WithTimeout(ctx, 5*time.Second)
	defer cancelRead()
	got, err := s.ListBillingUserDirectory(readCtx)
	if err != nil {
		t.Fatal(err)
	}
	want := []BillingUserDirectoryEntry{
		{UserID: member.ID, Username: "alice", DisplayName: "Alice", Role: UserRoleMember, Status: StatusActive,
			BalanceUSD: balance, GroupID: &first, GroupIDs: []string{first, second}},
		{UserID: legacy.ID, Username: "legacy", DisplayName: "legacy", Role: UserRoleMember, Status: StatusDisabled,
			BalanceUSD: "0.000000000000", GroupID: &mirror, GroupIDs: []string{mirror}},
		{UserID: owner.ID, Username: "zed", DisplayName: "Zed", Role: UserRoleOwner, Status: StatusActive,
			BalanceUSD: "0.000000000000", GroupIDs: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("billing user directory = %+v, want %+v", got, want)
	}
}
