//go:build darwin && arm64 && cgo

package component

import (
	"math"
	"runtime"
	"testing"

	"github.com/shirou/gopsutil/v3/cpu"
)

// On M5 Pro the old CPU probe crashed before TestMain. Trigger lazy clock
// discovery as well as the real resource and request-pool calculations.
func TestAppleSiliconNativeResources(t *testing.T) {
	info, err := cpu.Info()
	if err != nil || len(info) == 0 {
		t.Fatalf("native CPU discovery failed: %v (%d entries)", err, len(info))
	}
	stats := GetSystemResources()
	if stats == nil || stats.CPUCores != runtime.NumCPU() || stats.GoMaxProcs != runtime.GOMAXPROCS(0) {
		t.Fatalf("wrong runtime capacity: %+v", stats)
	}
	if stats.TotalMemoryMB == 0 || stats.AvailMemoryMB == 0 || stats.AvailMemoryMB > stats.TotalMemoryMB {
		t.Fatalf("invalid native memory statistics: %+v", stats)
	}
	for name, value := range map[string]float64{"CPU": stats.CPUUsagePercent, "memory": stats.MemUsagePercent} {
		if math.IsNaN(value) || value < 0 || value > 100 {
			t.Fatalf("%s usage is not a percentage: %v", name, value)
		}
	}
	workers, queue := CalculateOptimalPoolSize()
	if workers < 2 || workers > 100 || queue != max(50, workers*10) {
		t.Fatalf("invalid request pool capacity: workers=%d queue=%d", workers, queue)
	}
}
