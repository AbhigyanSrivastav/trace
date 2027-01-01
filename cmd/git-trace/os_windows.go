package main

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	lockFileEx     = kernel32.NewProc("LockFileEx")
	setConsoleMode = kernel32.NewProc("SetConsoleMode")
	consoleInfo    = kernel32.NewProc("GetConsoleScreenBufferInfo")
)

// lock waits until no other trace command uses the history. Closing the file releases it.
func lock(f *os.File) error {
	const exclusive = 2
	var overlapped syscall.Overlapped
	if ok, _, err := lockFileEx.Call(f.Fd(), exclusive, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped))); ok == 0 {
		return err
	}
	return nil
}

// terminalSize reports false if f is not a terminal that understands colour codes.
func terminalSize(f *os.File) (width, height int, ok bool) {
	var mode uint32
	if syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode) != nil {
		return 0, 0, false
	}
	const virtualTerminal = 4
	if ok, _, _ := setConsoleMode.Call(f.Fd(), uintptr(mode|virtualTerminal)); ok == 0 {
		return 0, 0, false
	}
	var info struct {
		size, cursor             [2]int16
		attributes               uint16
		left, top, right, bottom int16
		largest                  [2]int16
	}
	if ok, _, _ := consoleInfo.Call(f.Fd(), uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0, 0, true
	}
	return int(info.right-info.left) + 1, int(info.bottom-info.top) + 1, true
}
