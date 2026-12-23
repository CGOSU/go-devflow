//go:build darwin || linux

package main

import (
	"os"
	"syscall"
	"unsafe"
)

func ttyColumns(out *os.File) int {
	if out == nil {
		return 0
	}
	conn, err := out.SyscallConn()
	if err != nil {
		return 0
	}
	var cols int
	err = conn.Control(func(fd uintptr) {
		// struct winsize has four unsigned shorts on Darwin and Linux.
		var size struct{ rows, cols, xpixel, ypixel uint16 }
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
		if errno == 0 {
			cols = int(size.cols)
		}
	})
	if err != nil {
		return 0
	}
	return cols
}
