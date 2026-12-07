//go:build !darwin

package host

import "context"

func isNativeDarwinRoot(_ string) bool          { return false }
func detectDarwinPlatform() Platform            { return Platform{} }
func readDarwinMemory() MemoryInfo              { return MemoryInfo{} }
func sampleDarwinCPU(_ context.Context) CPUInfo { return CPUInfo{} }
func readDarwinUptimeSeconds() uint64           { return 0 }
func readDarwinLoadAvg() *LoadAvg               { return nil }
func readDarwinNetRaw() *netRaw                 { return nil }
func readDarwinMounts() ([]Mount, error)        { return nil, nil }
