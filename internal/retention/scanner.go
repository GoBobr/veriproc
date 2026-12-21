package retention

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// OrphanEntry is a top-level directory under working_root_base.
type OrphanEntry struct {
	Name    string
	Path    string
	ModTime time.Time
}

// ArchiveEntry is a top-level entry directly under an archive root.
type ArchiveEntry struct {
	ArchiveID string
	Name      string
	Path      string
	ModTime   time.Time
	Size      int64
	IsDir     bool
}

// Scanner enumerates filesystem candidates for retention. It never removes
// anything; deletion is performed by the cleanup worker.
type Scanner interface {
	ScanWorkingRootOrphans(ctx context.Context, base string) ([]OrphanEntry, error)
	ScanArchiveEntries(ctx context.Context, archiveID, root string) ([]ArchiveEntry, error)
}

// LocalScanner is the default filesystem scanner.
type LocalScanner struct{}

// ScanWorkingRootOrphans lists top-level directories under base.
func (LocalScanner) ScanWorkingRootOrphans(ctx context.Context, base string) ([]OrphanEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, fmt.Errorf("scan working_root_base %q: %w", base, err)
	}
	out := make([]OrphanEntry, 0)
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("stat %q: %w", filepath.Join(base, e.Name()), err)
		}
		out = append(out, OrphanEntry{
			Name:    e.Name(),
			Path:    filepath.Join(base, e.Name()),
			ModTime: info.ModTime().UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ScanArchiveEntries lists only top-level entries under root.
func (LocalScanner) ScanArchiveEntries(ctx context.Context, archiveID, root string) ([]ArchiveEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("archive %s root %q: %w", archiveID, root, err)
	}
	out := make([]ArchiveEntry, 0, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("archive %s stat %q: %w", archiveID, e.Name(), err)
		}
		out = append(out, ArchiveEntry{
			ArchiveID: archiveID,
			Name:      e.Name(),
			Path:      filepath.Join(root, e.Name()),
			ModTime:   info.ModTime().UTC(),
			Size:      info.Size(),
			IsDir:     info.IsDir(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
