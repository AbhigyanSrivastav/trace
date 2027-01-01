//go:build !windows

package main

import (
	"os"
	"syscall"
)

// lock waits until no other trace command uses the history. Closing the file releases it.
func lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }
