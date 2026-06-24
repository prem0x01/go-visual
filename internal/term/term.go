// Package term provides the small set of terminal facilities this program needs
// — querying the window size, switching stdin to raw mode for key reads, and
// the ANSI escape sequences for flicker-free redraws — using only raw ioctls.
package term

import (
	"os"
	"syscall"
	"unsafe"
)

// ANSI control sequences.
const (
	HideCursor  = "\033[?25l"
	ShowCursor  = "\033[?25h"
	Home        = "\033[H" // move cursor to top-left without clearing
	ClearScreen = "\033[2J"
)

// Linux ioctl numbers for the calls we issue (asm-generic/ioctls.h).
const (
	tiocGWinSz = 0x5413
	tcGetS     = 0x5401
	tcSetS     = 0x5402
)

type winsize struct {
	rows, cols     uint16
	xpixel, ypixel uint16
}

// Size returns the terminal's rows and columns, falling back to 24×80 if the
// query fails (e.g. output is redirected).
func Size() (rows, cols int) {
	var ws winsize
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdout.Fd(),
		tiocGWinSz, uintptr(unsafe.Pointer(&ws)))
	if errno != 0 || ws.rows == 0 || ws.cols == 0 {
		return 24, 80
	}
	return int(ws.rows), int(ws.cols)
}

// termios mirrors the kernel struct termios (NCCS = 19) used by TCGETS/TCSETS.
type termios struct {
	iflag uint32
	oflag uint32
	cflag uint32
	lflag uint32
	line  uint8
	cc    [19]uint8
}

// lflag bits.
const (
	echo   = 0x0008 // ECHO
	icanon = 0x0002 // ICANON
)

// RawMode disables canonical input and echo on stdin so single keypresses are
// readable immediately. ISIG is left enabled, so Ctrl+C still raises SIGINT.
// The returned restore func reverts the terminal; call it before exit. If stdin
// is not a TTY, restore is a no-op and ok is false.
func RawMode() (restore func(), ok bool) {
	fd := os.Stdin.Fd()
	var orig termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, tcGetS,
		uintptr(unsafe.Pointer(&orig))); errno != 0 {
		return func() {}, false
	}

	raw := orig
	raw.lflag &^= echo | icanon
	// VMIN=0, VTIME=1: reads return after 0.1s even with no input, so the key
	// reader can notice shutdown instead of blocking forever. (VMIN=6, VTIME=5)
	raw.cc[6] = 0
	raw.cc[5] = 1
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, tcSetS,
		uintptr(unsafe.Pointer(&raw))); errno != 0 {
		return func() {}, false
	}

	return func() {
		syscall.Syscall(syscall.SYS_IOCTL, fd, tcSetS, uintptr(unsafe.Pointer(&orig)))
	}, true
}
