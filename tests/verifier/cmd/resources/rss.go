//go:build darwin || linux

package main

import (
	"runtime"
	"syscall"
)

func peakRSS() int64 {
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) != nil {
		return 0
	}
	n := int64(usage.Maxrss)
	if runtime.GOOS == "linux" {
		n *= 1024
	}
	return n
}
