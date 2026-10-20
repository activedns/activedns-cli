//go:build !linux

package cli

import "os"

// ttySize is the fallback for the systems the releases do not cover: a
// character device is taken for a terminal of the usual width. That calls
// /dev/null a terminal too, which costs an invisible escape sequence and
// nothing else.
func ttySize(f *os.File) (int, bool) {
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return 0, false
	}
	return defaultWidth, true
}
