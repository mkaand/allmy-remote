package main

import "testing"

func TestInteractiveUpdateAdmission(t *testing.T) {
	for mask := 0; mask < 32; mask++ {
		idle := interactiveUpdateIdle(mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0, mask&16 != 0)
		if idle != (mask == 0) {
			t.Fatalf("update admission mismatch for mask %d", mask)
		}
	}
}
