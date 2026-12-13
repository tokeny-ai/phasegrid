//go:build !windows

package governance

import (
	"os"
	"runtime/metrics"
	"strconv"
	"strings"
)

// SampleProcessRSSBytes reads /proc/self/statm on Linux or falls back to runtime/metrics on macOS/BSD.
func SampleProcessRSSBytes() uint64 {
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 2 {
			if pages, pErr := strconv.ParseUint(fields[1], 10, 64); pErr == nil && pages > 0 {
				return pages * uint64(os.Getpagesize())
			}
		}
	}
	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindUint64 {
		return samples[0].Value.Uint64()
	}
	return 0
}
