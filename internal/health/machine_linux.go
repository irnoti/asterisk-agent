package health

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func readMachine() *Machine {
	m := &Machine{CPUs: runtime.NumCPU()}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			m.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		m.MemPct = memPct(string(b))
	}
	// the fullest of the disks Asterisk writes to: recordings and logs are often on their own partition
	for _, p := range []string{"/", "/var", "/var/log", "/var/spool/asterisk"} {
		var st syscall.Statfs_t
		if syscall.Statfs(p, &st) != nil {
			continue
		}
		used := st.Blocks - st.Bfree
		if total := used + st.Bavail; total > 0 {
			m.DiskPct = max(m.DiskPct, int((used*100+total-1)/total))
		}
	}
	return m
}

func memPct(meminfo string) int {
	kb := map[string]int{}
	for _, l := range strings.Split(meminfo, "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			kb[f[0]], _ = strconv.Atoi(f[1])
		}
	}
	free, ok := kb["MemAvailable:"]
	if !ok { // kernels before 3.14
		free = kb["MemFree:"] + kb["Buffers:"] + kb["Cached:"]
	}
	if kb["MemTotal:"] == 0 {
		return 0
	}
	return max(0, 100-free*100/kb["MemTotal:"])
}
