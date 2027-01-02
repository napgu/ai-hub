package identity

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestPasskeyRelyingParty(t *testing.T) {
	service, err := New(&store.Store{}, Config{
		RPID: "gateway.example", RPOrigins: []string{"https://gateway.example"},
		TokenPepper: make([]byte, 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	rp := service.webAuthn.Config
	if rp.RPDisplayName != "水源喵" || rp.RPID != "gateway.example" ||
		len(rp.RPOrigins) != 1 || rp.RPOrigins[0] != "https://gateway.example" {
		t.Fatalf("unexpected Passkey relying party %q, %q, %v", rp.RPDisplayName, rp.RPID, rp.RPOrigins)
	}
}

func TestChallengeIsSingleUse(t *testing.T) {
	challenges := newChallengeStore(time.Minute)
	id, err := challenges.put(pendingCeremony{kind: pendingLogin, expiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.take(id, pendingLogin); err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.take(id, pendingLogin); !errors.Is(err, ErrInvalidCeremony) {
		t.Fatalf("expected replay rejection, got %v", err)
	}
}

func TestChallengeKindCannotBeSwapped(t *testing.T) {
	challenges := newChallengeStore(time.Minute)
	id, err := challenges.put(pendingCeremony{kind: pendingReauthentication, expiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.take(id, pendingLogin); !errors.Is(err, ErrInvalidCeremony) {
		t.Fatalf("expected kind rejection, got %v", err)
	}
}

func TestRegistrationChallengeOnlyRequiresNoticeForNewAccounts(t *testing.T) {
	challenges := newChallengeStore(time.Minute)
	id, err := challenges.put(pendingCeremony{kind: pendingInvitation})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.takeRegistration(id, false); !errors.Is(err, ErrRegistrationNoticeRequired) {
		t.Fatalf("registration without notice: %v", err)
	}
	if _, err := challenges.takeRegistration(id, true); err != nil {
		t.Fatalf("retry after acknowledgement: %v", err)
	}
	if _, err := challenges.takeRegistration(id, true); !errors.Is(err, ErrInvalidCeremony) {
		t.Fatalf("registration replay: %v", err)
	}
	if _, err := challenges.takeRegistration(id, false); !errors.Is(err, ErrInvalidCeremony) {
		t.Fatalf("registration replay without notice: %v", err)
	}
	recovery, err := challenges.put(pendingCeremony{kind: pendingRecoveryInvitation})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.takeRegistration(recovery, false); err != nil {
		t.Fatalf("recovery without notice: %v", err)
	}
}

func TestValidateNames(t *testing.T) {
	if _, _, err := validateNames("alice-01", "Alice"); err != nil {
		t.Fatal(err)
	}
	for _, username := range []string{"ab", "0alice", "alice@example.com", "爱丽丝"} {
		if _, _, err := validateNames(username, "Alice"); !errors.Is(err, ErrInvalidUsername) {
			t.Fatalf("username %q was accepted", username)
		}
	}
}

func TestValidateCredentialNickname(t *testing.T) {
	if got, err := validateCredentialNickname("  手机安全密钥  "); err != nil || got != "手机安全密钥" {
		t.Fatalf("valid nickname = %q, %v", got, err)
	}
	for _, nickname := range []string{"", "   ", strings.Repeat("密", 81), string([]byte{0xff})} {
		if _, err := validateCredentialNickname(nickname); !errors.Is(err, ErrInvalidNickname) {
			t.Fatalf("nickname %q was accepted: %v", nickname, err)
		}
	}
}
