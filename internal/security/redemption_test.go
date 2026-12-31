package security

import (
	"bytes"
	"strings"
	"testing"
)

func TestRedemptionCode(t *testing.T) {
	for _, kind := range []string{"GIFT", "TOPUP", "SUB", "RATE"} {
		code, err := GenerateRedemptionCode(kind)
		if err != nil || !strings.HasPrefix(code, kind+"-") {
			t.Fatal("invalid generated code", err)
		}
		got, h, err := RedemptionDigest(code)
		if err != nil || got != kind || len(h) != 32 {
			t.Fatal("invalid digest", err)
		}
		for _, variant := range []string{code, strings.ToLower(code), strings.ReplaceAll(code, "-", " "), strings.ReplaceAll(code, "-", "")} {
			_, actual, err := RedemptionDigest(variant)
			if err != nil || !bytes.Equal(h, actual) || RedactText(variant) != RedactedValue {
				t.Fatal("normalization or redaction failed")
			}
		}
		_, modified, _ := RedemptionDigest("SUB" + strings.TrimPrefix(code, kind))
		if kind != "SUB" && bytes.Equal(h, modified) {
			t.Fatal("digest did not bind card kind")
		}
	}
	for _, bad := range []string{"", "GIFT-DEMO-0000", "GIFT-" + strings.Repeat("I", 26), "UNSUPPORTED-" + strings.Repeat("A", 26), "RATE-" + strings.Repeat("Z", 26)} {
		if _, _, err := RedemptionDigest(bad); err == nil {
			t.Fatal("invalid code accepted")
		}
	}
}
