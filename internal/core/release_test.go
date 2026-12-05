package core

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestReleaseIdentity(t *testing.T) {
	h := Handler(func() bool { return true }, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/version", nil))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unexpected release response")
	}
	var v struct {
		Version  string `json:"version"`
		Revision string `json:"revision"`
		Sequence uint64 `json:"sequence"`
		Schema   int    `json:"expected_schema"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Version != "development" || v.Revision != "unknown" || v.Sequence != 0 || v.Schema != schemaVersion {
		t.Fatal("unexpected default development identity")
	}
}
