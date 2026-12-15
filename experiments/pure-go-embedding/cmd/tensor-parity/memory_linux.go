//go:build linux

package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func peakRSSBytes() (uint64, string) {
	file, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, "unavailable"
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "VmHWM:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			break
		}
		kilobytes, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			break
		}
		return kilobytes * 1024, "/proc/self/status VmHWM"
	}
	return 0, "unavailable"
}
