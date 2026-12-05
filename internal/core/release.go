package core

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// Link-time identity, not environment-controlled runtime claims. Schema is
// the binary's expected schema, not a report of a live database inspection.
var (
	releaseVersion  = "development"
	releaseRevision = "unknown"
	releaseSequence = "0"
)

func versionResponse(w http.ResponseWriter, _ *http.Request) {
	sequence, _ := strconv.ParseUint(releaseSequence, 10, 64)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Version  string `json:"version"`
		Revision string `json:"revision"`
		Sequence uint64 `json:"sequence"`
		Schema   int    `json:"expected_schema"`
	}{releaseVersion, releaseRevision, sequence, schemaVersion})
}
