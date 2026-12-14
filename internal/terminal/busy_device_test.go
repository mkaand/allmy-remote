package terminal

import (
	"testing"

	"github.com/mkaand/allmy-remote/internal/media"
)

func TestBusyDeviceIncludesDrainingPair(t *testing.T) {
	h := NewHub()
	defer h.Close()
	done := make(chan struct{})
	close(done)
	// Model the precise interval after cancellation but before the relay
	// worker removes its pair. No socket or worker scheduling race is needed.
	h.pairs["draining"] = &terminalPair{session: media.Session{Binding: media.Binding{Device: "device-a"}, Done: done}}
	if !h.BusyDevice("device-a") || h.BusyDevice("device-b") {
		t.Fatal("draining device exclusion failed")
	}
	delete(h.pairs, "draining")
	if h.BusyDevice("device-a") {
		t.Fatal("released pair still blocks device")
	}
}
