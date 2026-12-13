package agent

import (
	"context"
	"net/http"
	"testing"
)

func TestIsolatedHelperRuntimeRejectsPublicOriginAndDeniedConsent(t *testing.T) {
	state := TerminalHelperState{Origin: "https://example.invalid", Device: testToken(16), Credential: "th1." + testToken(32)}
	start := func(context.Context, uint16, uint16) (TerminalProcess, error) {
		t.Fatal("denied runtime started a process")
		return nil, nil
	}
	if err := RunIsolatedTerminalHelper(context.Background(), state, http.DefaultClient, func() bool { return true }, start, nil); err == nil {
		t.Fatal("public helper runtime accepted")
	}
	state.Origin = "https://127.0.0.1:12345"
	if err := RunIsolatedTerminalHelper(context.Background(), state, http.DefaultClient, func() bool { return false }, start, nil); err == nil {
		t.Fatal("helper runtime ignored local denial")
	}
}
