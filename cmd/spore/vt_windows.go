//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

const enableVirtualTerminalProcessing = 0x0004

// enableANSI turns on Windows Virtual Terminal Processing so ANSI colors and
// cursor clearing render cleanly in PowerShell 5.1, cmd.exe, and Windows Terminal.
func enableANSI() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getMode := kernel32.NewProc("GetConsoleMode")
	setMode := kernel32.NewProc("SetConsoleMode")
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := f.Fd()
		var mode uint32
		r, _, _ := getMode.Call(h, uintptr(unsafe.Pointer(&mode)))
		if r != 0 {
			_, _, _ = setMode.Call(h, uintptr(mode|enableVirtualTerminalProcessing))
		}
	}
}

func isInteractiveTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}
