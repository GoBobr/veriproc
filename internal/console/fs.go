package console

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// FileKind classifies a directory entry for UI rendering.
type FileKind string

const (
	KindDirectory FileKind = "directory"
	KindText      FileKind = "text"
	KindLog       FileKind = "log"
	KindBinary    FileKind = "binary"
	KindSymlink   FileKind = "symlink"
	KindUnknown   FileKind = "unknown"
)

// TreeEntry describes one filesystem entry returned by the working-root
// browser.
type TreeEntry struct {
	Name           string    `json:"name"`
	Path           string    `json:"path"`
	IsDir          bool      `json:"is_dir"`
	Size           int64     `json:"size"`
	ModTime        time.Time `json:"mod_time"`
	Kind           FileKind  `json:"kind"`
	SymlinkTarget  string    `json:"symlink_target,omitempty"`
	SymlinkEscapes bool      `json:"symlink_escapes,omitempty"`
}

// TreeResponse is the directory-listing payload returned to the frontend.
type TreeResponse struct {
	WorkingRoot string      `json:"working_root"`
	Path        string      `json:"path"`
	Entries     []TreeEntry `json:"entries"`
}

// PreviewResponse is the file-preview payload returned to the frontend.
type PreviewResponse struct {
	WorkingRoot  string     `json:"working_root"`
	Path         string     `json:"path"`
	Kind         FileKind   `json:"kind"`
	Size         int64      `json:"size"`
	ModTime      time.Time  `json:"mod_time"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	Offset       int64      `json:"offset"`
	Mode         string     `json:"mode,omitempty"`
	Truncated    bool       `json:"truncated"`
	Bytes        int        `json:"bytes_returned"`
	Content      string     `json:"content,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	AroundOffset *int64     `json:"around_offset,omitempty"`
}

// SearchMaxLines is the maximum number of matching lines returned in one
// whole-file search response.
const SearchMaxLines = 100

// SearchMatch is one matching line returned by SearchFile.
type SearchMatch struct {
	ByteOffset int64  `json:"byte_offset"`
	LineNumber int64  `json:"line_number"`
	Text       string `json:"text"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// SearchResponse is a bounded page of whole-file search results.
type SearchResponse struct {
	WorkingRoot string        `json:"working_root"`
	Path        string        `json:"path"`
	Query       string        `json:"query"`
	Matches     []SearchMatch `json:"matches"`
	NextCursor  string        `json:"next_cursor,omitempty"`
	Size        int64         `json:"size"`
	ModTime     time.Time     `json:"mod_time"`
}

// PreviewOptions controls how PreviewFile reads a file window.
type PreviewOptions struct {
	MaxBytes int64
	Mode     string // "head" (default) or "tail"
	// Offset, when non-nil, requests a forward byte window starting at that
	// position instead of the default head start or tail window.
	Offset *int64
	// Around, when non-nil, requests a bounded, line-aligned window around
	// the byte offset of a matching line.
	Around *int64
}

// SearchOptions controls whole-file search traversal and continuation.
type SearchOptions struct {
	Cursor    string
	Direction string // "forward" (default) or "backward"
	MaxBytes  int64
}

// Errors returned by the filesystem layer.
var (
	ErrPathEscape       = errors.New("console: path escapes working root")
	ErrSymlinkEsc       = errors.New("console: symlink escapes working root")
	ErrNotAllowed       = errors.New("console: working root outside allowed bases")
	ErrNotFoundFS       = errors.New("console: not found")
	ErrIsDirectory      = errors.New("console: target is a directory")
	ErrTooLarge         = errors.New("console: file exceeds preview limit")
	ErrInvalidQuery     = errors.New("console: search query is required")
	ErrInvalidCursor    = errors.New("console: invalid search cursor")
	ErrInvalidDirection = errors.New("console: invalid search direction")
	ErrFileChanged      = errors.New("console: file changed during search")
	ErrNotText          = errors.New("console: file is not text")
)

// ValidateWorkingRoot ensures the supplied absolute path lies within one of
// the allowed bases configured for the instance.
func ValidateWorkingRoot(allowedRoots []string, workingRoot string) (string, error) {
	if workingRoot == "" {
		return "", errors.New("console: empty working root")
	}
	abs, err := filepath.Abs(workingRoot)
	if err != nil {
		return "", fmt.Errorf("console: abs working root: %w", err)
	}
	abs = filepath.Clean(abs)
	if len(allowedRoots) == 0 {
		return "", ErrNotAllowed
	}
	for _, base := range allowedRoots {
		if abs == base || strings.HasPrefix(abs, ensureTrailingSep(base)) {
			return abs, nil
		}
	}
	return "", ErrNotAllowed
}

func ensureTrailingSep(p string) string {
	if strings.HasSuffix(p, string(os.PathSeparator)) {
		return p
	}
	return p + string(os.PathSeparator)
}

// resolveInsideRoot joins root and rel, refusing any traversal that would
// escape root either lexically or via symlinks.
func resolveInsideRoot(root, rel string) (string, error) {
	// Reject ".." components on the raw input before any normalization. We
	// intentionally do not let filepath.Clean silently collapse "/.." back
	// to "/" — that pattern is exactly what a traversal attempt looks like
	// and must surface as an error.
	rel = strings.TrimPrefix(rel, "/")
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", ErrPathEscape
		}
	}
	rel = filepath.Clean("/" + rel)[1:]
	joined := filepath.Join(root, rel)
	cleaned := filepath.Clean(joined)
	if cleaned != root && !strings.HasPrefix(cleaned, ensureTrailingSep(root)) {
		return "", ErrPathEscape
	}
	// Symlink resolution: verify every symlink component stays rooted under
	// root. Unlike filepath.EvalSymlinks, this still detects an escaping link
	// when its target is missing or inaccessible (for example a host path not
	// mounted in the console container): the listed entry must still be
	// reported as escaping rather than falling through to a preview 404.
	if err := checkSymlinksInsideRoot(root, cleaned, 0); err != nil {
		return "", err
	}
	return cleaned, nil
}

// checkSymlinksInsideRoot walks abs component by component and returns
// ErrSymlinkEsc when any symlink resolves outside root. Missing components
// are not an escape: the lexical containment check in resolveInsideRoot has
// already accepted the path.
func checkSymlinksInsideRoot(root, abs string, depth int) error {
	if depth > 40 {
		return ErrSymlinkEsc
	}
	root = filepath.Clean(root)
	abs = filepath.Clean(abs)
	if abs == root {
		return nil
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return ErrPathEscape
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	cur := root
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, lerr := os.Lstat(cur)
		if lerr != nil {
			// Missing or inaccessible component cannot be resolved further;
			// lexical containment already holds and os.Stat will report the
			// precise error to the caller.
			return nil
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		link, rerr := os.Readlink(cur)
		if rerr != nil {
			return nil
		}
		var next string
		if filepath.IsAbs(link) {
			next = filepath.Clean(link)
		} else {
			next = filepath.Clean(filepath.Join(filepath.Dir(cur), link))
		}
		if next != root && !strings.HasPrefix(next, ensureTrailingSep(root)) {
			return ErrSymlinkEsc
		}
		candidate := next
		if rest := parts[i+1:]; len(rest) > 0 {
			candidate = filepath.Join(append([]string{next}, rest...)...)
		}
		candidate = filepath.Clean(candidate)
		if candidate != root && !strings.HasPrefix(candidate, ensureTrailingSep(root)) {
			return ErrSymlinkEsc
		}
		if candidate == abs {
			return ErrSymlinkEsc
		}
		return checkSymlinksInsideRoot(root, candidate, depth+1)
	}
	return nil
}

// ListTree returns one directory listing scoped inside workingRoot.
//
// workingRoot must already have been validated against the instance's
// allowed bases via ValidateWorkingRoot.
func ListTree(workingRoot, rel string) (*TreeResponse, error) {
	target, err := resolveInsideRoot(workingRoot, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFoundFS
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("console: not a directory: %s", rel)
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	out := &TreeResponse{
		WorkingRoot: workingRoot,
		Path:        rel,
		Entries:     make([]TreeEntry, 0, len(dirEntries)),
	}
	for _, de := range dirEntries {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		childRel := filepath.ToSlash(filepath.Join(rel, de.Name()))
		entry := TreeEntry{
			Name:    de.Name(),
			Path:    childRel,
			IsDir:   de.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
			Kind:    classifyEntry(de, fi),
		}
		if entry.Kind == KindSymlink {
			absChild := filepath.Join(target, de.Name())
			if link, lerr := os.Readlink(absChild); lerr == nil {
				entry.SymlinkTarget = link
			}
			// Never follow a symlink that escapes the working root. For a
			// contained link, expose the resolved target metadata so the
			// browser can still display its kind and navigate directories.
			if _, rerr := resolveInsideRoot(workingRoot, childRel); errors.Is(rerr, ErrSymlinkEsc) || errors.Is(rerr, ErrPathEscape) {
				entry.SymlinkEscapes = true
			} else if rerr == nil {
				if tfi, serr := os.Stat(absChild); serr == nil {
					entry.IsDir = tfi.IsDir()
					entry.Size = tfi.Size()
					entry.ModTime = tfi.ModTime()
				}
			}
		}
		out.Entries = append(out.Entries, entry)
	}
	sort.Slice(out.Entries, func(i, j int) bool {
		if out.Entries[i].IsDir != out.Entries[j].IsDir {
			return out.Entries[i].IsDir
		}
		return out.Entries[i].Name < out.Entries[j].Name
	})
	return out, nil
}

func classifyEntry(de os.DirEntry, fi os.FileInfo) FileKind {
	mode := fi.Mode()
	switch {
	case mode&os.ModeSymlink != 0:
		return KindSymlink
	case de.IsDir():
		return KindDirectory
	}
	switch strings.ToLower(filepath.Ext(de.Name())) {
	case ".log":
		return KindLog
	case ".txt", ".md", ".json", ".yaml", ".yml", ".csv", ".xml", ".sh", ".py", ".go", ".out", ".err":
		return KindText
	}
	return KindUnknown
}

// PreviewFile returns an inline preview of target file, or an error when the
// file cannot be safely rendered. maxBytes caps the inline size.
func PreviewFile(workingRoot, rel string, maxBytes int64) (*PreviewResponse, error) {
	return PreviewFileWithOptions(workingRoot, rel, PreviewOptions{MaxBytes: maxBytes})
}

// PreviewFileWithOptions returns an inline preview of target file, or an error
// when the file cannot be safely rendered. It reads only the requested bounded
// window, so large logs can be inspected without loading from the beginning.
func PreviewFileWithOptions(workingRoot, rel string, opts PreviewOptions) (*PreviewResponse, error) {
	target, err := resolveInsideRoot(workingRoot, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFoundFS
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, ErrIsDirectory
	}
	limit := opts.MaxBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	mode := strings.TrimSpace(strings.ToLower(opts.Mode))
	if opts.Around != nil {
		mode = "around"
		if *opts.Around < 0 {
			return nil, fmt.Errorf("console: negative preview around offset")
		}
	} else {
		if mode == "" {
			mode = "head"
		}
		if mode != "tail" {
			mode = "head"
		}
	}
	if opts.Offset != nil && *opts.Offset < 0 {
		return nil, fmt.Errorf("console: negative preview offset")
	}
	if reason := skipPreviewReadReason(target, info); reason != "" {
		modTime, createdAt := fileMetadata(target, info)
		return &PreviewResponse{
			WorkingRoot: workingRoot,
			Path:        rel,
			Kind:        KindBinary,
			Size:        info.Size(),
			ModTime:     modTime,
			CreatedAt:   createdAt,
			Offset:      0,
			Mode:        mode,
			Truncated:   false,
			Bytes:       0,
			Reason:      reason,
		}, nil
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if opts.Around != nil {
		return previewAroundWindow(f, info, workingRoot, rel, target, limit, *opts.Around)
	}
	offset := int64(0)
	readLimit := limit + 1
	if opts.Offset != nil {
		offset = *opts.Offset
		if offset > info.Size() {
			offset = info.Size()
		}
	} else if mode == "tail" {
		readLimit = limit
		if info.Size() > limit {
			offset = info.Size() - limit
		}
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
	}
	buf := make([]byte, readLimit)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	truncated := offset > 0 || int64(n) > limit
	if truncated && int64(n) > limit {
		n = int(limit)
	}
	data := buf[:n]
	if offset > 0 {
		data, offset = trimLeadingPartialUTF8(data, offset)
	}
	if mode == "head" && offset+int64(len(data)) < info.Size() && len(data) > 0 {
		data = trimTrailingPartialUTF8(data)
	}
	bytesReturned := len(data)
	modTime, createdAt := fileMetadata(target, info)
	if isText(data) {
		kind := KindText
		if strings.EqualFold(filepath.Ext(target), ".log") {
			kind = KindLog
		}
		return &PreviewResponse{
			WorkingRoot: workingRoot,
			Path:        rel,
			Kind:        kind,
			Size:        info.Size(),
			ModTime:     modTime,
			CreatedAt:   createdAt,
			Offset:      offset,
			Mode:        mode,
			Truncated:   truncated,
			Bytes:       bytesReturned,
			Content:     string(data),
		}, nil
	}
	return &PreviewResponse{
		WorkingRoot: workingRoot,
		Path:        rel,
		Kind:        KindBinary,
		Size:        info.Size(),
		ModTime:     modTime,
		CreatedAt:   createdAt,
		Offset:      offset,
		Mode:        mode,
		Truncated:   truncated,
		Bytes:       bytesReturned,
		Reason:      "binary content; preview not rendered",
	}, nil
}

// previewAroundWindow returns a bounded, line-aligned window around around,
// which is expected to be the byte offset of the start of a matching line.
func previewAroundWindow(
	f *os.File,
	info os.FileInfo,
	workingRoot, rel, target string,
	limit, around int64,
) (*PreviewResponse, error) {
	if limit <= 0 {
		limit = 1 << 20
	}
	size := info.Size()
	if around < 0 {
		return nil, fmt.Errorf("console: negative preview around offset")
	}
	if around > size {
		around = size
	}
	start := around
	if around > 0 {
		budget := limit / 3
		if budget > 0 {
			prefixStart := around - budget
			if prefixStart < 0 {
				prefixStart = 0
			}
			prefix := make([]byte, around-prefixStart)
			n, err := f.ReadAt(prefix, prefixStart)
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			prefix = prefix[:n]
			if idx := bytes.IndexByte(prefix, '\n'); idx >= 0 {
				start = prefixStart + int64(idx+1)
			} else if prefixStart == 0 {
				start = 0
			}
		}
	}
	readWindow := func(windowStart int64) ([]byte, bool, error) {
		if windowStart > size {
			windowStart = size
		}
		remaining := size - windowStart
		if remaining < 0 {
			remaining = 0
		}
		readLen := limit + 1
		if remaining < readLen {
			readLen = remaining
		}
		if readLen <= 0 {
			return nil, windowStart > 0, nil
		}
		buf := make([]byte, readLen)
		n, err := f.ReadAt(buf, windowStart)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		buf = buf[:n]
		truncated := windowStart > 0 || int64(n) > limit
		if int64(n) > limit {
			buf = buf[:limit]
		}
		return buf, truncated, nil
	}
	data, truncated, err := readWindow(start)
	if err != nil {
		return nil, err
	}
	aroundOffset := around - start
	if aroundOffset < 0 {
		aroundOffset = 0
	}
	// If leading context consumed the window and cut the target line, retry
	// from the matching line start so a target line that fits is complete.
	if truncated && aroundOffset > 0 && bytes.IndexByte(data[aroundOffset:], '\n') < 0 {
		start = around
		data, truncated, err = readWindow(start)
		if err != nil {
			return nil, err
		}
		aroundOffset = 0
	}
	if truncated {
		data = trimTrailingPartialUTF8(data)
		if lastNL := bytes.LastIndexByte(data, '\n'); lastNL >= 0 && int64(lastNL) >= aroundOffset {
			data = data[:lastNL+1]
		}
		truncated = start > 0 || start+int64(len(data)) < size
	}
	bytesReturned := len(data)
	modTime, createdAt := fileMetadata(target, info)
	response := &PreviewResponse{
		WorkingRoot:  workingRoot,
		Path:         rel,
		Kind:         KindText,
		Size:         size,
		ModTime:      modTime,
		CreatedAt:    createdAt,
		Offset:       start,
		Mode:         "around",
		Truncated:    truncated,
		Bytes:        bytesReturned,
		Content:      string(data),
		AroundOffset: &aroundOffset,
	}
	if isText(data) {
		if strings.EqualFold(filepath.Ext(target), ".log") {
			response.Kind = KindLog
		}
		return response, nil
	}
	response.Kind = KindBinary
	response.Content = ""
	response.Bytes = 0
	response.AroundOffset = nil
	response.Reason = "binary content; preview not rendered"
	return response, nil
}

// maxPreviewSniffBytes bounds content sniffing for files with an unknown
// extension. Files larger than this are reported as binary metadata only.
const maxPreviewSniffBytes = int64(64 << 20)

var knownBinaryExts = map[string]bool{
	".tar": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true,
	".zip": true, ".7z": true, ".rar": true,
	".h5": true, ".hdf": true, ".hdf5": true, ".he5": true, ".nc": true, ".nc4": true, ".ncf": true,
	".bin": true, ".dat": true, ".so": true, ".a": true, ".o": true, ".obj": true,
	".exe": true, ".dll": true, ".jar": true, ".class": true, ".pyc": true, ".pdf": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true,
	".tiff": true, ".tif": true, ".db": true, ".sqlite": true, ".sqlite3": true,
	".parquet": true, ".xlsx": true, ".docx": true, ".pptx": true,
	".mp4": true, ".mov": true, ".avi": true, ".wav": true, ".mp3": true,
}

var likelyTextExts = map[string]bool{
	".log": true, ".txt": true, ".md": true, ".rst": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true, ".ini": true,
	".csv": true, ".tsv": true, ".xml": true, ".html": true, ".htm": true,
	".css": true, ".js": true, ".ts": true, ".sh": true, ".py": true, ".go": true,
	".c": true, ".h": true, ".cpp": true, ".hpp": true, ".java": true, ".sql": true,
	".out": true, ".err": true, ".cfg": true, ".conf": true, ".tex": true, ".nml": true,
	".job": true, ".batch": true,
}

// skipPreviewReadReason returns a non-empty reason when a file should be
// reported as binary metadata without opening or reading it. This avoids any
// I/O on large archives/data products such as multi-gigabyte CDM tar files.
func skipPreviewReadReason(path string, info os.FileInfo) string {
	ext := strings.ToLower(filepath.Ext(path))
	if knownBinaryExts[ext] {
		return "binary file; preview not rendered"
	}
	if info.Size() > maxPreviewSniffBytes && !likelyTextExts[ext] {
		return "large non-text file; preview not rendered"
	}
	return ""
}

// fileMetadata returns the portable modification time and, when the platform
// exposes it, the filesystem creation time.
func fileMetadata(path string, info os.FileInfo) (time.Time, *time.Time) {
	mod := info.ModTime()
	if created, ok := fileCreationTime(path, info); ok && !created.IsZero() {
		return mod, &created
	}
	return mod, nil
}

func trimTrailingPartialUTF8(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	for i := 1; i < utf8.UTFMax && i < len(data); i++ {
		if utf8.Valid(data[:len(data)-i]) {
			return data[:len(data)-i]
		}
	}
	return data
}

func trimLeadingPartialUTF8(data []byte, offset int64) ([]byte, int64) {
	if utf8.Valid(data) {
		return data, offset
	}
	for i := 1; i < len(data) && i <= utf8.UTFMax; i++ {
		if utf8.Valid(data[i:]) {
			return data[i:], offset + int64(i)
		}
	}
	return data, offset
}

type searchCursor struct {
	Direction string
	Offset    int64
	Line      int64
	Size      int64
	ModNano   int64
}

func normalizeSearchDirection(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "forward":
		return "forward", nil
	case "backward":
		return "backward", nil
	default:
		return "", ErrInvalidDirection
	}
}

func encodeSearchCursor(c searchCursor) string {
	if c.Direction == "" {
		c.Direction = "forward"
	}
	raw := fmt.Sprintf("%s,%d,%d,%d,%d", c.Direction, c.Offset, c.Line, c.Size, c.ModNano)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeSearchCursor(cursor string) (searchCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return searchCursor{}, ErrInvalidCursor
	}
	parts := strings.Split(string(raw), ",")
	direction := "forward"
	valsStart := 0
	if len(parts) == 5 {
		direction, err = normalizeSearchDirection(parts[0])
		if err != nil {
			return searchCursor{}, ErrInvalidCursor
		}
		valsStart = 1
	} else if len(parts) != 4 {
		return searchCursor{}, ErrInvalidCursor
	}
	vals := make([]int64, 4)
	for i := 0; i < 4; i++ {
		v, err := strconv.ParseInt(parts[valsStart+i], 10, 64)
		if err != nil {
			return searchCursor{}, ErrInvalidCursor
		}
		vals[i] = v
	}
	return searchCursor{
		Direction: direction,
		Offset:    vals[0],
		Line:      vals[1],
		Size:      vals[2],
		ModNano:   vals[3],
	}, nil
}

// SearchFile searches the complete contents of a text/log file for a
// case-insensitive literal substring. Results are returned in bounded pages;
// the cursor advances past a complete source line so continuation cannot
// repeat a truncated line.
func SearchFile(ctx context.Context, workingRoot, rel, query, cursor string, maxBytes int64) (*SearchResponse, error) {
	return SearchFileWithOptions(ctx, workingRoot, rel, query, SearchOptions{
		Cursor:   cursor,
		MaxBytes: maxBytes,
	})
}

// SearchFileWithOptions searches in the requested direction and returns a
// bounded page of matching lines. Forward pages advance toward EOF; backward
// pages scan in bounded chunks from the cursor/EOF toward BOF.
func SearchFileWithOptions(ctx context.Context, workingRoot, rel, query string, opts SearchOptions) (*SearchResponse, error) {
	if strings.TrimSpace(query) == "" {
		return nil, ErrInvalidQuery
	}
	direction, err := normalizeSearchDirection(opts.Direction)
	if err != nil {
		return nil, err
	}
	target, err := resolveInsideRoot(workingRoot, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFoundFS
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, ErrIsDirectory
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	probe := make([]byte, 512)
	nProbe, _ := f.ReadAt(probe, 0)
	if bytes.IndexByte(probe[:nProbe], 0) >= 0 {
		return nil, ErrNotText
	}
	if direction == "backward" {
		return searchBackward(ctx, f, info, workingRoot, rel, query, opts.Cursor, maxBytes)
	}
	startOffset := int64(0)
	startLine := int64(1)
	if opts.Cursor != "" {
		c, err := decodeSearchCursor(opts.Cursor)
		if err != nil {
			return nil, err
		}
		if c.Direction != "forward" {
			return nil, ErrInvalidCursor
		}
		if c.Size != info.Size() || c.ModNano != info.ModTime().UnixNano() {
			return nil, ErrFileChanged
		}
		if c.Offset < 0 || c.Offset > info.Size() || c.Line < 1 {
			return nil, ErrInvalidCursor
		}
		startOffset, startLine = c.Offset, c.Line
	}
	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return nil, err
		}
	}
	reader := bufio.NewReaderSize(f, 64*1024)
	qLower := strings.ToLower(query)
	keepLen := len(query)*4 + 8
	matches := make([]SearchMatch, 0)
	var usedBytes int64
	offset := startOffset
	lineNo := startLine
	var nextCursor string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, perr := reader.Peek(1); perr == io.EOF {
			break
		} else if perr != nil {
			return nil, perr
		}
		lineByteOffset := offset
		var display []byte
		displayTruncated := false
		matched := false
		tail := ""
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			chunk, rerr := reader.ReadSlice('\n')
			if len(chunk) > 0 {
				offset += int64(len(chunk))
				content := chunk
				hasNL := content[len(content)-1] == '\n'
				if hasNL {
					content = content[:len(content)-1]
					if len(content) > 0 && content[len(content)-1] == '\r' {
						content = content[:len(content)-1]
					}
				}
				if !matched {
					comb := tail + string(content)
					if strings.Contains(strings.ToLower(comb), qLower) {
						matched = true
					}
					if len(comb) > keepLen {
						tail = comb[len(comb)-keepLen:]
					} else {
						tail = comb
					}
				}
				remaining := maxBytes - usedBytes
				if int64(len(display)) < remaining {
					space := int(remaining - int64(len(display)))
					if len(content) <= space {
						display = append(display, content...)
					} else {
						display = append(display, content[:space]...)
						displayTruncated = true
					}
				} else if len(content) > 0 {
					displayTruncated = true
				}
				if hasNL {
					break
				}
			}
			if rerr == bufio.ErrBufferFull {
				continue
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return nil, rerr
			}
		}
		if matched {
			text := string(display)
			matches = append(matches, SearchMatch{
				ByteOffset: lineByteOffset,
				LineNumber: lineNo,
				Text:       text,
				Truncated:  displayTruncated,
			})
			usedBytes += int64(len(text))
		}
		lineNo++
		if matched && (len(matches) >= SearchMaxLines || usedBytes >= maxBytes) {
			if _, perr := reader.Peek(1); perr == nil {
				nextCursor = encodeSearchCursor(searchCursor{
					Direction: "forward",
					Offset:    offset,
					Line:      lineNo,
					Size:      info.Size(),
					ModNano:   info.ModTime().UnixNano(),
				})
			} else if perr != io.EOF {
				return nil, perr
			}
			break
		}
	}
	return &SearchResponse{
		WorkingRoot: workingRoot,
		Path:        rel,
		Query:       query,
		Matches:     matches,
		NextCursor:  nextCursor,
		Size:        info.Size(),
		ModTime:     info.ModTime(),
	}, nil
}

const searchScanBlockBytes = 64 * 1024

func countSearchLines(ctx context.Context, f *os.File, size int64) (int64, error) {
	if size == 0 {
		return 0, nil
	}
	buf := make([]byte, searchScanBlockBytes)
	var offset int64
	var newlines int64
	var lastByte byte
	for offset < size {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		want := int64(len(buf))
		if remaining := size - offset; remaining < want {
			want = remaining
		}
		n, err := f.ReadAt(buf[:want], offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if n == 0 {
			break
		}
		chunk := buf[:n]
		newlines += int64(bytes.Count(chunk, []byte{'\n'}))
		lastByte = chunk[n-1]
		offset += int64(n)
	}
	total := newlines
	if lastByte != '\n' {
		total++
	}
	return total, nil
}

func readByteAt(f *os.File, offset int64) (byte, error) {
	var b [1]byte
	_, err := f.ReadAt(b[:], offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	return b[0], nil
}

func searchBackward(
	ctx context.Context,
	f *os.File,
	info os.FileInfo,
	workingRoot, rel, query, cursor string,
	maxBytes int64,
) (*SearchResponse, error) {
	size := info.Size()
	scanEnd := size
	lineNo := int64(0)
	if cursor != "" {
		c, err := decodeSearchCursor(cursor)
		if err != nil {
			return nil, err
		}
		if c.Direction != "backward" {
			return nil, ErrInvalidCursor
		}
		if c.Size != size || c.ModNano != info.ModTime().UnixNano() {
			return nil, ErrFileChanged
		}
		if c.Offset < 0 || c.Offset > size || c.Line < 1 {
			return nil, ErrInvalidCursor
		}
		scanEnd = c.Offset
		lineNo = c.Line
	} else if size > 0 {
		total, err := countSearchLines(ctx, f, size)
		if err != nil {
			return nil, err
		}
		lineNo = total
	}
	qLower := strings.ToLower(query)
	keepLen := len(query)*4 + 8
	matches := make([]SearchMatch, 0)
	var usedBytes int64
	var nextCursor string

	haveLine := false
	lineEnd := scanEnd
	rightNewline := false
	matched := false
	var suffixPrefix []byte
	stop := false

	emitLine := func(start int64) error {
		contentEnd := lineEnd
		if rightNewline && contentEnd > start {
			last, err := readByteAt(f, contentEnd-1)
			if err != nil {
				return err
			}
			if last == '\r' {
				contentEnd--
			}
		}
		if matched {
			remaining := maxBytes - usedBytes
			if remaining < 0 {
				remaining = 0
			}
			lineLen := contentEnd - start
			if lineLen < 0 {
				lineLen = 0
			}
			displayLen := lineLen
			truncated := false
			if displayLen > remaining {
				displayLen = remaining
				truncated = true
			}
			text := ""
			if displayLen > 0 {
				buf := make([]byte, displayLen)
				n, err := f.ReadAt(buf, start)
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				text = string(buf[:n])
			}
			matches = append(matches, SearchMatch{
				ByteOffset: start,
				LineNumber: lineNo,
				Text:       text,
				Truncated:  truncated,
			})
			usedBytes += int64(len(text))
			if len(matches) >= SearchMaxLines || usedBytes >= maxBytes {
				stop = true
				if start > 0 && lineNo > 1 {
					nextCursor = encodeSearchCursor(searchCursor{
						Direction: "backward",
						Offset:    start,
						Line:      lineNo - 1,
						Size:      size,
						ModNano:   info.ModTime().UnixNano(),
					})
				}
			}
		}
		return nil
	}
	resetLine := func(end int64, rightNL bool) {
		lineEnd = end
		rightNewline = rightNL
		haveLine = true
		matched = false
		suffixPrefix = nil
	}
	feedContent := func(segment []byte) {
		if len(segment) == 0 {
			return
		}
		haveLine = true
		if matched {
			return
		}
		comb := string(segment) + string(suffixPrefix)
		if strings.Contains(strings.ToLower(comb), qLower) {
			matched = true
			return
		}
		if len(comb) > keepLen {
			suffixPrefix = []byte(comb[:keepLen])
		} else {
			suffixPrefix = []byte(comb)
		}
	}

	pos := scanEnd
	for pos > 0 && !stop {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blockStart := pos - searchScanBlockBytes
		if blockStart < 0 {
			blockStart = 0
		}
		buf := make([]byte, pos-blockStart)
		n, err := f.ReadAt(buf, blockStart)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if n == 0 {
			break
		}
		buf = buf[:n]
		segEnd := len(buf)
		for segEnd > 0 && !stop {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			idx := bytes.LastIndexByte(buf[:segEnd], '\n')
			if idx < 0 {
				feedContent(buf[:segEnd])
				segEnd = 0
				break
			}
			if idx+1 < segEnd {
				feedContent(buf[idx+1 : segEnd])
			}
			nlPos := blockStart + int64(idx)
			if haveLine {
				lineStart := nlPos + 1
				if err := emitLine(lineStart); err != nil {
					return nil, err
				}
				if stop {
					break
				}
				lineNo--
			}
			resetLine(nlPos, true)
			segEnd = idx
		}
		if stop {
			break
		}
		pos = blockStart
	}
	if !stop && pos == 0 && size > 0 && haveLine {
		if err := emitLine(0); err != nil {
			return nil, err
		}
	}
	return &SearchResponse{
		WorkingRoot: workingRoot,
		Path:        rel,
		Query:       query,
		Matches:     matches,
		NextCursor:  nextCursor,
		Size:        size,
		ModTime:     info.ModTime(),
	}, nil
}

// isText returns true when buf appears to be valid UTF-8 text without binary
// control characters. Heuristic: reject NUL bytes and require valid utf8.
func isText(buf []byte) bool {
	if len(buf) == 0 {
		return true
	}
	for _, b := range buf {
		if b == 0 {
			return false
		}
	}
	return utf8.Valid(buf)
}
