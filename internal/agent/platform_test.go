package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnrollPlatformLinux(t *testing.T) {
	for _, responsePlatform := range []string{"linux", "windows", "mock"} {
		t.Run(responsePlatform, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/enrollment/exchange" || json.NewDecoder(r.Body).Decode(&body) != nil || body["platform"] != "linux" || body["grant"] != testToken(32) {
					t.Error("invalid enrollment request")
					w.WriteHeader(400)
					return
				}
				w.WriteHeader(201)
				_ = json.NewEncoder(w).Encode(map[string]string{"id": testToken(16), "credential": testToken(32), "platform": responsePlatform})
			}))
			defer server.Close()
			state, err := EnrollPlatform(context.Background(), server.URL, testToken(32), "linux", server.Client())
			if responsePlatform == "linux" {
				if err != nil || !state.Valid() {
					t.Fatal("Linux enrollment rejected")
				}
			} else if err == nil {
				t.Fatal("mismatched platform accepted")
			}
		})
	}
}

func TestEnrollPlatformRejectsUnsupported(t *testing.T) {
	for _, platform := range []string{"", "mock", "Linux", "other"} {
		if _, err := EnrollPlatform(context.Background(), "https://example.invalid", testToken(32), platform, nil); err == nil {
			t.Fatal("unsupported platform accepted")
		}
	}
}
