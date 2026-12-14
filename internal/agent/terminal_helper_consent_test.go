//go:build linux || windows

package agent

import (
	"encoding/json"
	"runtime"
	"testing"
)

func TestHelperConsentDefaultOffAndBinding(t *testing.T) {
	principal := "1000"
	if runtime.GOOS == "windows" {
		principal = "S-1-5-21-1-2-3-1000"
	}
	c := helperLocalConsent{Version: 1, Enabled: true, Origin: "https://example.invalid", Device: testToken(16), Principal: principal}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeHelperConsent(raw); err != nil || got != c {
		t.Fatal("valid helper consent rejected")
	}
	for _, change := range []func(*helperLocalConsent){
		func(c *helperLocalConsent) { c.Enabled = false },
		func(c *helperLocalConsent) { c.Version = 0 },
		func(c *helperLocalConsent) { c.Device = "invalid" },
		func(c *helperLocalConsent) { c.Origin = "http://example.invalid" },
		func(c *helperLocalConsent) { c.Principal = "" },
		func(c *helperLocalConsent) { c.Principal = "0" },
	} {
		other := c
		change(&other)
		data, _ := json.Marshal(other)
		if _, err := decodeHelperConsent(data); err == nil {
			t.Fatal("invalid helper consent accepted")
		}
	}
	for _, data := range [][]byte{nil, []byte("{}"), append(raw, []byte("{}")...), []byte(`{"enabled":true,"unknown":true}`)} {
		if _, err := decodeHelperConsent(data); err == nil {
			t.Fatal("invalid consent record accepted")
		}
	}
	if (helperLocalAuthorization{}).allowed() {
		t.Fatal("missing authorization accepted")
	}
}
