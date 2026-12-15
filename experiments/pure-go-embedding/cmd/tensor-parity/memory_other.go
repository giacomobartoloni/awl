//go:build !linux && !darwin && !windows

package main

func peakRSSBytes() (uint64, string) {
	return 0, "unavailable"
}
