package cli

import (
	"os"
	"syscall"
	"unsafe"
)

// ttySize asks the kernel for the window size of f. The call works on a
// terminal and fails on everything else, so it answers both questions at
// once: whether to draw a live line at all, and how wide it may be. It is
// asked again for every frame, which is how a window that is resized while a
// command runs keeps its line intact.
//
// This is the one place the CLI touches an ioctl. The alternative, guessing
// from the file mode, calls /dev/null a terminal.
func ttySize(f *os.File) (int, bool) {
	var ws struct {
		rows, cols, xpixel, ypixel uint16
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(),
		uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return 0, false
	}
	if ws.cols == 0 {
		return defaultWidth, true
	}
	return int(ws.cols), true
}
