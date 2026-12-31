package server

import (
	"strings"
	"testing"
)

func TestDrawRequestFields(t *testing.T) {
	const valid = `{"pool":{"guarantee":0,"tiers":[{"equal":true,"prizes":[{"benefit":{"kind":"SUB","period_count":0}}]}]}}`
	if err := validateCardObject([]byte(valid), 0); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{
		{`"guarantee":0,`, `"Guarantee":0,`}, {`"guarantee":0,`, ""},
		{`"equal":true`, `"equal":true,"equal":false`},
		{`"benefit"`, `"expiry":"days","expiry":"forever","benefit"`},
		{`"benefit"`, `"batch_id":"","benefit"`},
		{`,"period_count":0`, ""},
		{`"period_count":0`, `"period_count":null`},
		{`"period_count":0`, `"period_count":1,"period_count":0`},
	} {
		body := strings.Replace(valid, bad[0], bad[1], 1)
		if validateCardObject([]byte(body), 0) == nil {
			t.Errorf("accepted ambiguous draw %s", body)
		}
	}
}
