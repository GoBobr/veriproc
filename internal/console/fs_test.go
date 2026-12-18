package console

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateWorkingRoot(t *testing.T) {
	base := t.TempDir()
	good := filepath.Join(base, "run1")
	if err := os.MkdirAll(good, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := ValidateWorkingRoot([]string{base}, good)
	if err != nil {
		t.Errorf("good path rejected: %v", err)
	}
	_, err = ValidateWorkingRoot([]string{base}, "/etc")
	if err == nil {
		t.Error("expected /etc to be rejected")
	}
}

func TestListTree_RejectsTraversal(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	if err := os.MkdirAll(filepath.Join(run, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "logs", "app.log"), []byte("hello\nworld"), 0o644); err != nil {
		t.Fatal(err)
	}
	// listing the run root itself
	tree, err := ListTree(run, "")
	if err != nil {
		t.Fatalf("list root: %v", err)
	}
	if len(tree.Entries) != 1 || tree.Entries[0].Name != "logs" {
		t.Fatalf("unexpected entries: %+v", tree.Entries)
	}
	// traversal
	if _, err := ListTree(run, "../"); err == nil {
		t.Error("expected ../ traversal to fail")
	}
	if _, err := ListTree(run, "logs/../../"); err == nil {
		t.Error("expected nested traversal to fail")
	}
}

func TestListTree_SymlinkEscapeBlocked(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	// Symlink inside the run points outside.
	if err := os.Symlink(outside, filepath.Join(run, "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := ListTree(run, "escape"); err == nil {
		t.Error("expected symlink escape to be rejected")
	}
}

func TestPreviewFile_TextAndBinary(t *testing.T) {
	run := t.TempDir()
	textPath := filepath.Join(run, "a.txt")
	if err := os.WriteFile(textPath, []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PreviewFile(run, "a.txt", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != KindText {
		t.Errorf("kind = %q, want text", out.Kind)
	}
	if !strings.HasPrefix(out.Content, "hello") {
		t.Errorf("content = %q", out.Content)
	}
	if out.Truncated {
		t.Error("small file should not be truncated")
	}

	// binary
	binPath := filepath.Join(run, "b.bin")
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = PreviewFile(run, "b.bin", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != KindBinary {
		t.Errorf("kind = %q, want binary", out.Kind)
	}
	if out.Content != "" {
		t.Errorf("binary content must not be rendered inline")
	}
}

func TestPreviewFile_TruncationAtLimit(t *testing.T) {
	run := t.TempDir()
	path := filepath.Join(run, "big.log")
	body := strings.Repeat("a", 2048)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PreviewFile(run, "big.log", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Truncated {
		t.Error("file exceeding limit should be truncated")
	}
	if int64(out.Bytes) != 1024 {
		t.Errorf("bytes = %d, want 1024", out.Bytes)
	}
	if out.Kind != KindLog {
		t.Errorf("kind = %q, want log", out.Kind)
	}
}

func TestPreviewFile_TailModeReadsEndOnly(t *testing.T) {
	run := t.TempDir()
	path := filepath.Join(run, "big.log")
	body := "first line\nsecond line\nlast line\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := PreviewFileWithOptions(run, "big.log", PreviewOptions{MaxBytes: 10, Mode: "tail"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != "tail" {
		t.Fatalf("mode = %q, want tail", out.Mode)
	}
	if !out.Truncated || out.Offset == 0 {
		t.Fatalf("tail preview should report truncation and offset: %+v", out)
	}
	if !strings.Contains(out.Content, "last line") {
		t.Fatalf("tail content = %q, want final line", out.Content)
	}
}

func TestPreviewFile_NotFound(t *testing.T) {
	run := t.TempDir()
	_, err := PreviewFile(run, "missing", 1024)
	if err != ErrNotFoundFS {
		t.Errorf("err = %v, want ErrNotFoundFS", err)
	}
}

func TestHideRun_Idempotent(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	key := HiddenRunKey{InstanceID: "vp1", StationID: "STA", TaskID: "t1", RetryIndex: 0}
	if err := db.HideRun(ctx, key, "alice", nowForTest()); err != nil {
		t.Fatal(err)
	}
	// Repeat. Must not error.
	if err := db.HideRun(ctx, key, "bob", nowForTest()); err != nil {
		t.Fatal(err)
	}
	hidden, err := db.HiddenForStation(ctx, "vp1", "STA")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hidden[key]; !ok {
		t.Fatal("hidden record missing")
	}
	if len(hidden) != 1 {
		t.Errorf("expected exactly one hidden row, got %d", len(hidden))
	}
}

func TestListTree_SymlinkTargetAndEscapeMetadata(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "inside.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(run, "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if err := os.Symlink("inside.txt", filepath.Join(run, "inside-link")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	tree, err := ListTree(run, "")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]TreeEntry{}
	for _, e := range tree.Entries {
		byName[e.Name] = e
	}
	escape := byName["escape"]
	if escape.Kind != KindSymlink || !escape.SymlinkEscapes || escape.SymlinkTarget != outside {
		t.Fatalf("escape entry = %+v, want symlink target %q escaping", escape, outside)
	}
	if escape.IsDir {
		t.Errorf("escaping symlink must not be marked as a navigable directory")
	}
	inside := byName["inside-link"]
	if inside.Kind != KindSymlink || inside.SymlinkEscapes || inside.SymlinkTarget != "inside.txt" {
		t.Fatalf("inside link entry = %+v, want non-escaping target inside.txt", inside)
	}
	if escape.Name == "" || inside.Size == 0 && inside.IsDir {
		t.Fatalf("unexpected contained symlink metadata: %+v", inside)
	}
}

func TestPreviewFile_BinaryMetadata(t *testing.T) {
	run := t.TempDir()
	path := filepath.Join(run, "data.bin")
	if err := os.WriteFile(path, []byte{0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := PreviewFile(run, "data.bin", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != KindBinary || out.Size != 4 {
		t.Fatalf("binary preview = %+v, want binary size 4", out)
	}
	if out.ModTime.IsZero() || !out.ModTime.Equal(fi.ModTime()) {
		t.Errorf("mod_time = %v, want %v", out.ModTime, fi.ModTime())
	}
	if out.CreatedAt != nil && out.CreatedAt.IsZero() {
		t.Errorf("created_at = %v, want non-zero when present", out.CreatedAt)
	}
}

func TestPreviewFileWithOptions_ExplicitOffset(t *testing.T) {
	run := t.TempDir()
	body := "0123456789abcdef"
	if err := os.WriteFile(filepath.Join(run, "a.log"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	offset := int64(4)
	out, err := PreviewFileWithOptions(run, "a.log", PreviewOptions{MaxBytes: 6, Mode: "head", Offset: &offset})
	if err != nil {
		t.Fatal(err)
	}
	if out.Offset != 4 || out.Bytes != 6 || out.Content != "456789" {
		t.Fatalf("window = %+v, want offset 4 bytes 6 content 456789", out)
	}
	if out.Size != int64(len(body)) || !out.Truncated {
		t.Errorf("window size/truncated = %d/%v, want %d/true", out.Size, out.Truncated, len(body))
	}
	// Reading at or past EOF returns an empty window without error.
	past := int64(len(body) + 10)
	out, err = PreviewFileWithOptions(run, "a.log", PreviewOptions{MaxBytes: 6, Mode: "head", Offset: &past})
	if err != nil {
		t.Fatal(err)
	}
	if out.Bytes != 0 || out.Content != "" || out.Offset != int64(len(body)) {
		t.Errorf("EOF window = %+v, want empty at offset %d", out, len(body))
	}
	// Explicit tail-offset window reads the requested preceding byte range.
	tailOff := int64(4)
	out, err = PreviewFileWithOptions(run, "a.log", PreviewOptions{MaxBytes: 6, Mode: "tail", Offset: &tailOff})
	if err != nil {
		t.Fatal(err)
	}
	if out.Offset != 4 || out.Content != "456789" || out.Bytes != 6 || out.Mode != "tail" {
		t.Fatalf("tail offset window = %+v, want offset 4 content 456789", out)
	}
}

func TestSearchFile_CaseInsensitiveAndPagination(t *testing.T) {
	run := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 105; i++ {
		b.WriteString("line ")
		b.WriteString(strconvItoa(i))
		b.WriteString(" ERROR something\n")
	}
	b.WriteString("no match here\n")
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := SearchFile(context.Background(), run, "app.log", "error", "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != SearchMaxLines {
		t.Fatalf("first page matches = %d, want %d", len(res.Matches), SearchMaxLines)
	}
	if res.NextCursor == "" {
		t.Fatal("expected continuation cursor for remaining matches")
	}
	if res.Matches[0].LineNumber != 1 || !strings.Contains(res.Matches[0].Text, "ERROR") {
		t.Fatalf("first match = %+v", res.Matches[0])
	}
	res2, err := SearchFile(context.Background(), run, "app.log", "error", res.NextCursor, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Matches) != 5 {
		t.Fatalf("second page matches = %d, want 5", len(res2.Matches))
	}
	if res2.Matches[0].LineNumber != 101 || res2.NextCursor != "" {
		t.Fatalf("second page = %+v", res2)
	}
}

func TestSearchFile_OversizedMatchingLineTruncatedAndAdvanced(t *testing.T) {
	run := t.TempDir()
	big := "needle-" + strings.Repeat("x", 200) + "\nsecond needle\n"
	if err := os.WriteFile(filepath.Join(run, "big.log"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := SearchFile(context.Background(), run, "big.log", "needle", "", 32)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 1 || !res.Matches[0].Truncated {
		t.Fatalf("first page = %+v, want one truncated matching line", res)
	}
	if len(res.Matches[0].Text) > 32 {
		t.Errorf("truncated line text length = %d, want <= 32", len(res.Matches[0].Text))
	}
	if res.NextCursor == "" {
		t.Fatal("expected cursor past oversized line")
	}
	res2, err := SearchFile(context.Background(), run, "big.log", "needle", res.NextCursor, 32)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Matches) != 1 || res2.Matches[0].LineNumber != 2 {
		t.Fatalf("second page = %+v, want line 2", res2)
	}
}

func TestSearchFile_ValidationContainmentAndChange(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	outside := filepath.Join(base, "outside.txt")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "a.log"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchFile(context.Background(), run, "a.log", "  ", "", 1024); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("empty query error = %v, want ErrInvalidQuery", err)
	}
	if _, err := SearchFile(context.Background(), run, "a.log", "needle", "not-a-cursor", 1024); !errors.Is(err, ErrInvalidCursor) {
		t.Errorf("bad cursor error = %v, want ErrInvalidCursor", err)
	}
	if err := os.Symlink(outside, filepath.Join(run, "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := SearchFile(context.Background(), run, "escape", "needle", "", 1024); !errors.Is(err, ErrSymlinkEsc) {
		t.Errorf("symlink escape error = %v, want ErrSymlinkEsc", err)
	}
	if _, err := SearchFile(context.Background(), run, "a.log", "needle", "", 1024); err != nil {
		t.Fatal(err)
	}
	// Build a real continuation with a multi-line file, then modify it.
	multi := "needle one\nneedle two\nneedle three\n"
	if err := os.WriteFile(filepath.Join(run, "multi.log"), []byte(multi), 0o644); err != nil {
		t.Fatal(err)
	}
	page1, err := SearchFile(context.Background(), run, "multi.log", "needle", "", 16)
	if err != nil {
		t.Fatal(err)
	}
	if page1.NextCursor == "" {
		t.Fatal("expected continuation cursor")
	}
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(run, "multi.log"), []byte(multi+"needle four\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchFile(context.Background(), run, "multi.log", "needle", page1.NextCursor, 1024); !errors.Is(err, ErrFileChanged) {
		t.Errorf("changed file error = %v, want ErrFileChanged", err)
	}
}

func TestSearchFile_BinaryRejectedAndCancellation(t *testing.T) {
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "b.bin"), []byte{0x00, 'n', 'e'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchFile(context.Background(), run, "b.bin", "ne", "", 1024); !errors.Is(err, ErrNotText) {
		t.Errorf("binary search error = %v, want ErrNotText", err)
	}
	if err := os.WriteFile(filepath.Join(run, "a.log"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SearchFile(ctx, run, "a.log", "needle", "", 1024); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled search error = %v, want context.Canceled", err)
	}
}

func TestListTree_SymlinkEscapeBlocked_StillListsTarget(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(run, "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	tree, err := ListTree(run, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Entries) != 1 || tree.Entries[0].SymlinkTarget != outside || !tree.Entries[0].SymlinkEscapes {
		t.Fatalf("tree = %+v", tree.Entries)
	}
	if _, err := ListTree(run, "escape"); err == nil {
		t.Error("expected navigation through escaping symlink to remain rejected")
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestListTree_UnreachableEscapingSymlinkStillMarked(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	if err := os.MkdirAll(filepath.Join(run, "input"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The target deliberately does not exist (as when a host path is not
	// mounted in the console container). The link must still be classified as
	// escaping and its literal target shown, instead of producing preview 404.
	target := filepath.Join(base, "not-mounted", "VJ243MA1.h5")
	if err := os.Symlink(target, filepath.Join(run, "input", "VJ243MA1.h5")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	tree, err := ListTree(run, "input")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Entries) != 1 {
		t.Fatalf("entries = %+v", tree.Entries)
	}
	entry := tree.Entries[0]
	if entry.Kind != KindSymlink || !entry.SymlinkEscapes || entry.SymlinkTarget != target {
		t.Fatalf("entry = %+v, want escaping symlink target %q", entry, target)
	}
	if _, err := PreviewFile(run, "input/VJ243MA1.h5", 1024); !errors.Is(err, ErrSymlinkEsc) {
		t.Errorf("preview error = %v, want ErrSymlinkEsc", err)
	}
	// A relative link escaping to an adjacent missing directory is also caught.
	if err := os.Symlink("../../not-mounted/VJ243MA1b.h5", filepath.Join(run, "input", "VJ243MA1b.h5")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	tree, err = ListTree(run, "input")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range tree.Entries {
		if e.Name == "VJ243MA1b.h5" {
			found = e.Kind == KindSymlink && e.SymlinkEscapes
		}
	}
	if !found {
		t.Errorf("relative escaping symlink not marked: %+v", tree.Entries)
	}
}

func TestListTree_ContainedBrokenSymlinkIsNotEscape(t *testing.T) {
	run := t.TempDir()
	if err := os.Symlink("missing-inside.txt", filepath.Join(run, "link")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	tree, err := ListTree(run, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Entries) != 1 || tree.Entries[0].SymlinkEscapes || tree.Entries[0].SymlinkTarget != "missing-inside.txt" {
		t.Fatalf("entry = %+v, want contained broken link", tree.Entries)
	}
}

func TestPreviewFile_LargeBinaryExtensionSkipsContentRead(t *testing.T) {
	run := t.TempDir()
	path := filepath.Join(run, "product.tar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(128 << 20); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := PreviewFileWithOptions(run, "product.tar", PreviewOptions{MaxBytes: 1024, Mode: "tail"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != KindBinary || out.Size != 128<<20 {
		t.Fatalf("preview = %+v, want binary size %d", out, 128<<20)
	}
	if out.Bytes != 0 || out.Content != "" || out.Reason == "" {
		t.Errorf("large binary preview must not read content: %+v", out)
	}
}

func TestPreviewFile_LargeUnknownFileSkipsContentRead(t *testing.T) {
	run := t.TempDir()
	path := filepath.Join(run, "product.xyz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxPreviewSniffBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := PreviewFileWithOptions(run, "product.xyz", PreviewOptions{MaxBytes: 1024, Mode: "head"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != KindBinary || out.Bytes != 0 || out.Content != "" {
		t.Errorf("large unknown-extension preview must skip content read: %+v", out)
	}
	if !strings.Contains(out.Reason, "large non-text") {
		t.Errorf("reason = %q, want large non-text reason", out.Reason)
	}
}
