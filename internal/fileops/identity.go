package fileops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
)

// Verification outcome constants. These are intentionally metadata-only:
// publication never reads file contents just to compare objects.
const (
	VerificationVerified         = "verified"
	VerificationVerifiedRecorded = "verified_recorded"
	VerificationMismatch         = "mismatch"
	VerificationUnverified       = "unverified"
	VerificationSkippedExisting  = "skipped_existing"
)

var (
	// ErrTargetNotFound indicates that the publication target does not exist.
	ErrTargetNotFound = errors.New("fileops: target not found")
	// ErrSourceNotFound indicates that the publication source does not exist.
	ErrSourceNotFound = errors.New("fileops: source not found")
)

// ObjectIdentity is the cheap filesystem identity used for publication
// decisions and crash recovery. Device/inode come from the platform stat
// structure; kind/size/link target keep checks portable when unavailable.
type ObjectIdentity struct {
	Kind       string `json:"kind"`
	Size       int64  `json:"size,omitempty"`
	Device     uint64 `json:"device,omitempty"`
	Inode      uint64 `json:"inode,omitempty"`
	Mode       uint32 `json:"mode,omitempty"`
	ModTime    int64  `json:"mtime,omitempty"`
	IsSymlink  bool   `json:"is_symlink,omitempty"`
	LinkTarget string `json:"link_target,omitempty"`
}

// VerifyResult carries the compared identities and the conservative outcome.
type VerifyResult struct {
	Outcome string         `json:"outcome"`
	Source  ObjectIdentity `json:"source"`
	Target  ObjectIdentity `json:"target"`
}

// Inspect returns metadata for path. For a symlink, Kind/Size/Device/Inode
// describe the link target (os.Stat semantics), while IsSymlink/LinkTarget
// preserve the link itself.
func Inspect(path string) (ObjectIdentity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return ObjectIdentity{}, err
	}
	id := identityFromInfo(info)
	if li, lerr := os.Lstat(path); lerr == nil && li.Mode()&os.ModeSymlink != 0 {
		id.IsSymlink = true
		if target, rerr := os.Readlink(path); rerr == nil {
			id.LinkTarget = target
		}
	}
	return id, nil
}

func identityFromInfo(info os.FileInfo) ObjectIdentity {
	id := ObjectIdentity{
		Size:    info.Size(),
		Mode:    uint32(info.Mode()),
		ModTime: info.ModTime().UnixNano(),
	}
	switch {
	case info.IsDir():
		id.Kind = ObjectKindDirectory
	case info.Mode().IsRegular():
		id.Kind = ObjectKindRegularFile
	default:
		id.Kind = "other"
	}
	// Reflect over syscall.Stat_t so this file remains buildable on platforms
	// whose stat structure differs. Missing fields simply leave device/inode 0.
	v := reflect.ValueOf(info.Sys())
	if v.IsValid() {
		v = reflect.Indirect(v)
		if v.IsValid() && v.Kind() == reflect.Struct {
			id.Device = uintField(v, "Dev")
			id.Inode = uintField(v, "Ino")
		}
	}
	return id
}

func uintField(v reflect.Value, name string) uint64 {
	f := v.FieldByName(name)
	if !f.IsValid() {
		return 0
	}
	switch f.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return f.Uint()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if f.Int() > 0 {
			return uint64(f.Int())
		}
	}
	return 0
}

// SameIdentity reports whether two observations identify the same filesystem
// object. Link text is authoritative for symlinks; otherwise device/inode is
// used when both sides provide it.
func SameIdentity(a, b ObjectIdentity) bool {
	if a.Kind != b.Kind || a.IsSymlink != b.IsSymlink {
		return false
	}
	if a.IsSymlink {
		return a.LinkTarget == b.LinkTarget
	}
	if a.Device != 0 && b.Device != 0 && a.Inode != 0 && b.Inode != 0 {
		return a.Device == b.Device && a.Inode == b.Inode &&
			a.Size == b.Size && a.ModTime == b.ModTime
	}
	return false
}

// VerifyTarget compares an existing target against the source using only
// stat/readlink metadata. A previously recorded target identity from the same
// publication may establish verified_recorded. Independent same-size regular
// files are deliberately reported as unverified, never assumed equal.
func VerifyTarget(source, target string, recorded *ObjectIdentity) (VerifyResult, error) {
	src, err := Inspect(source)
	if err != nil {
		if os.IsNotExist(err) {
			return VerifyResult{}, ErrSourceNotFound
		}
		return VerifyResult{}, fmt.Errorf("inspect source: %w", err)
	}
	dst, err := Inspect(target)
	if err != nil {
		if os.IsNotExist(err) {
			return VerifyResult{Source: src}, ErrTargetNotFound
		}
		return VerifyResult{Source: src}, fmt.Errorf("inspect target: %w", err)
	}
	res := VerifyResult{Source: src, Target: dst}
	if SameIdentity(src, dst) {
		res.Outcome = VerificationVerified
		return res, nil
	}
	// A symlink publication points at the source path itself.
	if dst.IsSymlink && dst.LinkTarget == source {
		res.Outcome = VerificationVerified
		return res, nil
	}
	if recorded != nil && SameIdentity(dst, *recorded) {
		res.Outcome = VerificationVerifiedRecorded
		return res, nil
	}
	if src.Kind != dst.Kind {
		res.Outcome = VerificationMismatch
		return res, nil
	}
	if src.Kind == ObjectKindDirectory {
		res.Outcome = VerificationMismatch
		return res, nil
	}
	if src.Size != dst.Size {
		res.Outcome = VerificationMismatch
		return res, nil
	}
	res.Outcome = VerificationUnverified
	return res, nil
}

// VerifyIdentity checks that target still matches the expected recorded
// identity. It is used after staging/rename and during crash recovery.
func VerifyIdentity(target string, expected ObjectIdentity) (ObjectIdentity, bool, error) {
	actual, err := Inspect(target)
	if err != nil {
		return ObjectIdentity{}, false, err
	}
	if expected.IsSymlink {
		if !actual.IsSymlink || actual.LinkTarget != expected.LinkTarget {
			return actual, false, nil
		}
		return actual, true, nil
	}
	if actual.Kind != expected.Kind {
		return actual, false, nil
	}
	if SameIdentity(actual, expected) {
		return actual, true, nil
	}
	// Portable fallback when device/inode is unavailable: the recorded staging
	// metadata must still agree on kind, size, and modification time.
	if expected.Device == 0 && expected.Inode == 0 && actual.Size == expected.Size &&
		actual.ModTime == expected.ModTime {
		return actual, true, nil
	}
	return actual, false, nil
}

// IdentityJSON is the JSON representation persisted in attempts.
type IdentityJSON = ObjectIdentity

// MarshalIdentity and UnmarshalIdentity keep JSON handling next to the type.
func MarshalIdentity(id ObjectIdentity) string {
	b, err := json.Marshal(id)
	if err != nil {
		return ""
	}
	return string(b)
}

func UnmarshalIdentity(s string) (ObjectIdentity, error) {
	if s == "" {
		return ObjectIdentity{}, nil
	}
	var id ObjectIdentity
	if err := json.Unmarshal([]byte(s), &id); err != nil {
		return ObjectIdentity{}, err
	}
	return id, nil
}
