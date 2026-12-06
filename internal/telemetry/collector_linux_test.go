package telemetry

import "testing"

func assertLinuxPercent(t *testing.T, got *uint8, want uint8) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("expected %d percent, got %v", want, got)
	}
}

func TestLinuxCPU(t *testing.T) {
	a, ok := parseLinuxCPU("cpu 100 0 50 800 50 0 0 0 20 0\ncpu0 100 0 50 800 50 0 0 0")
	if !ok || a.total != 1000 || a.idle != 850 {
		t.Fatalf("unexpected counters: %+v", a)
	}
	b, ok := parseLinuxCPU("cpu 120 0 60 860 60 0 0 0 30 0")
	if !ok {
		t.Fatal("second sample rejected")
	}
	assertLinuxPercent(t, linuxCPUPercent(a, b), 30)
	if linuxCPUPercent(b, a) != nil || linuxCPUPercent(a, a) != nil {
		t.Fatal("invalid delta accepted")
	}
	if _, ok := parseLinuxCPU("cpu 1 2 malformed"); ok {
		t.Fatal("invalid counters accepted")
	}
}

func TestLinuxRAM(t *testing.T) {
	assertLinuxPercent(t, parseLinuxRAM("MemTotal: 1000 kB\nMemAvailable: 750 kB\n"), 25)
	for _, data := range []string{"", "MemTotal: 0 kB\nMemAvailable: 0 kB", "MemTotal: 100 kB\nMemAvailable: 101 kB"} {
		if parseLinuxRAM(data) != nil {
			t.Fatal("invalid memory accepted")
		}
	}
}

func TestLinuxDisk(t *testing.T) {
	assertLinuxPercent(t, linuxDiskPercent(110, 60, 50), 50)
	if linuxDiskPercent(0, 0, 0) != nil || linuxDiskPercent(100, 101, 10) != nil {
		t.Fatal("invalid filesystem counters accepted")
	}
}

func TestLinuxCollector(t *testing.T) {
	collect := LinuxCollector()
	first := collect()
	if first.CPU != nil || first.RAM == nil || first.Disk == nil {
		t.Fatal("unexpected first sample")
	}
	second := collect()
	for _, value := range []*uint8{second.CPU, second.RAM, second.Disk} {
		if value != nil && *value > 100 {
			t.Fatal("out-of-range telemetry")
		}
	}
}
