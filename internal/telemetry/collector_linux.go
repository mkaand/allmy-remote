package telemetry

import (
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

type cpuCounters struct {
	total uint64
	idle  uint64
}

func parseLinuxCPU(data string) (cpuCounters, bool) {
	fields := strings.Fields(strings.SplitN(data, "\n", 2)[0])
	if len(fields) < 9 || fields[0] != "cpu" {
		return cpuCounters{}, false
	}
	var c cpuCounters
	// guest and guest_nice are already included in user and nice.
	for i := 1; i <= 8; i++ {
		n, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil || n > ^uint64(0)-c.total {
			return cpuCounters{}, false
		}
		c.total += n
		if i == 4 || i == 5 {
			c.idle += n
		}
	}
	return c, true
}

func linuxPercent(used, total uint64) *uint8 {
	if total == 0 || used > total {
		return nil
	}
	p := uint8(float64(used) * 100 / float64(total))
	return &p
}

func linuxCPUPercent(previous, current cpuCounters) *uint8 {
	if current.total <= previous.total || current.idle < previous.idle {
		return nil
	}
	total, idle := current.total-previous.total, current.idle-previous.idle
	if idle > total {
		return nil
	}
	return linuxPercent(total-idle, total)
}

func parseLinuxRAM(data string) *uint8 {
	var total, available uint64
	var haveTotal, haveAvailable bool
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		if fields[0] != "MemTotal:" && fields[0] != "MemAvailable:" {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return nil
		}
		switch fields[0] {
		case "MemTotal:":
			total, haveTotal = value, true
		case "MemAvailable:":
			available, haveAvailable = value, true
		}
	}
	if !haveTotal || !haveAvailable || available > total {
		return nil
	}
	return linuxPercent(total-available, total)
}

func linuxDiskPercent(blocks, free, available uint64) *uint8 {
	if free > blocks || available > free {
		return nil
	}
	used := blocks - free
	return linuxPercent(used, used+available)
}

// LinuxCollector returns a bounded current-user collector for the existing
// telemetry protocol. Unavailable measurements are omitted, not fabricated.
func LinuxCollector() func() Metrics {
	var mu sync.Mutex
	var previous cpuCounters
	var havePrevious bool
	return func() Metrics {
		mu.Lock()
		defer mu.Unlock()
		var out Metrics
		if data, err := os.ReadFile("/proc/stat"); err == nil {
			if current, ok := parseLinuxCPU(string(data)); ok {
				if havePrevious {
					out.CPU = linuxCPUPercent(previous, current)
				}
				previous, havePrevious = current, true
			} else {
				havePrevious = false
			}
		} else {
			havePrevious = false
		}
		if data, err := os.ReadFile("/proc/meminfo"); err == nil {
			out.RAM = parseLinuxRAM(string(data))
		}
		var stat unix.Statfs_t
		if unix.Statfs("/", &stat) == nil {
			out.Disk = linuxDiskPercent(stat.Blocks, stat.Bfree, stat.Bavail)
		}
		return out
	}
}
