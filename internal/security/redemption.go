package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
)

var redemptionAlphabet = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)
var ErrRedemptionCode = errors.New("invalid redemption code")

func GenerateRedemptionCode(kind string) (string, error) {
	switch kind {
	case "GIFT", "TOPUP", "SUB", "RATE":
	default:
		return "", ErrRedemptionCode
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	x := redemptionAlphabet.EncodeToString(b[:])
	return strings.Join([]string{kind, x[:5], x[5:10], x[10:15], x[15:20], x[20:]}, "-"), nil
}

// RedemptionDigest covers the prefix as well as the full random body. Reject
// alternate encodings of the last block rather than treating them as new codes.
func RedemptionDigest(input string) (string, []byte, error) {
	if len(input) > 100 {
		return "", nil, ErrRedemptionCode
	}
	v := strings.ToUpper(strings.TrimSpace(input))
	v = strings.NewReplacer("-", "", " ", "", "－", "").Replace(v)
	if len(v) < 29 {
		return "", nil, ErrRedemptionCode
	}
	prefix, body := v[:len(v)-26], v[len(v)-26:]
	switch prefix {
	case "GIFT", "TOPUP", "SUB", "RATE":
	default:
		return "", nil, ErrRedemptionCode
	}
	b, err := redemptionAlphabet.DecodeString(body)
	if err != nil || len(b) != 16 || redemptionAlphabet.EncodeToString(b) != body {
		return "", nil, ErrRedemptionCode
	}
	digest := sha256.Sum256([]byte("redemption-card-v1\x00" + v))
	return prefix, digest[:], nil
}
