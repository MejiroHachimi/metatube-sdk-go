package service

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Include native allocations in the process high-water mark. Sample only
// while jobs run, without adding an endpoint or a background polling loop.
func (g *Gateway) logMemory() {
	now := time.Now().Unix()
	last := g.lastMemoryLog.Load()
	if now-last < 10 || !g.lastMemoryLog.CompareAndSwap(last, now) {
		return
	}
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return
	}
	var rss, peak int64
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "VmRSS:") || strings.HasPrefix(line, "VmHWM:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			n, _ := strconv.ParseInt(fields[1], 10, 64)
			if fields[0] == "VmRSS:" {
				rss = n
			} else {
				peak = n
			}
		}
	}
	g.cache.mu.Lock()
	used := g.cache.bytes
	g.cache.mu.Unlock()
	slog.Info("metatube_memory", "rss_kib", rss, "peak_rss_kib", peak, "cache_bytes", used, "cache_limit_bytes", g.cache.capacity)
}
