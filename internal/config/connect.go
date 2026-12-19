package config

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const ThirdPartyAppPrefix = "thirdparty_"

var connectID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidConnectApp checks the public fields only. An ID is not proof of origin.
func ValidConnectApp(id, name string) bool {
	return connectID.MatchString(id) && id != ThirdPartyAppPrefix &&
		strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 80 &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func parseConnectApps(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var apps map[string]string
	if err := json.Unmarshal([]byte(raw), &apps); err != nil || apps == nil {
		return nil, errors.New("GATEWAY_CONNECT_APPS must be a JSON object mapping official app IDs to names")
	}
	for id, name := range apps {
		if !ValidConnectApp(id, name) || strings.HasPrefix(id, ThirdPartyAppPrefix) {
			return nil, errors.New("GATEWAY_CONNECT_APPS contains an invalid official ID or display name")
		}
	}
	return apps, nil
}
