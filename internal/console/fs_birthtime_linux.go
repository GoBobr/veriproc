//go:build linux

package console

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// fileCreationTime returns the filesystem creation (birth) time when the
// underlying filesystem and kernel expose it through statx. It falls back to
// ok=false so callers can use the modification time instead.
func fileCreationTime(path string, _ os.FileInfo) (time.Time, bool) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_BTIME, &st); err != nil {
		return time.Time{}, false
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return time.Time{}, false
	}
	return time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)), true
}
