//go:build !linux

package console

import (
	"os"
	"time"
)

// fileCreationTime is unavailable on this platform; callers fall back to the
// modification time.
func fileCreationTime(_ string, _ os.FileInfo) (time.Time, bool) {
	return time.Time{}, false
}
