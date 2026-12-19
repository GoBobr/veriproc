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

func TestSearchFile_ByteOffsetsAndBackwardOrder(t *testing.T) {
	run := t.TempDir()
	body := "zero\nneedle one\nskip\nneedle two\n"
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fwd, err := SearchFile(context.Background(), run, "app.log", "needle", "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(fwd.Matches) != 2 {
		t.Fatalf("forward matches = %+v", fwd.Matches)
	}
	off1 := strings.Index(body, "needle one")
	off2 := strings.Index(body, "needle two")
	if fwd.Matches[0].ByteOffset != int64(off1) || fwd.Matches[1].ByteOffset != int64(off2) {
		t.Fatalf("forward byte offsets = %d,%d want %d,%d", fwd.Matches[0].ByteOffset, fwd.Matches[1].ByteOffset, off1, off2)
	}
	back, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Matches) != 2 {
		t.Fatalf("backward matches = %+v", back.Matches)
	}
	if back.Matches[0].LineNumber != 4 || back.Matches[1].LineNumber != 2 {
		t.Fatalf("backward line order = %+v", back.Matches)
	}
	if back.Matches[0].ByteOffset != int64(off2) || back.Matches[1].ByteOffset != int64(off1) {
		t.Fatalf("backward byte offsets = %d,%d want %d,%d", back.Matches[0].ByteOffset, back.Matches[1].ByteOffset, off2, off1)
	}
	if back.Matches[0].Text != "needle two" || back.Matches[1].Text != "needle one" {
		t.Fatalf("backward texts = %+v", back.Matches)
	}
}

func TestSearchFile_BackwardPagination(t *testing.T) {
	run := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 105; i++ {
		b.WriteString("line ")
		b.WriteString(strconvItoa(i))
		b.WriteString(" needle\n")
	}
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	page1, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(page1.Matches) != SearchMaxLines || page1.NextCursor == "" {
		t.Fatalf("backward page1 len=%d cursor=%q", len(page1.Matches), page1.NextCursor)
	}
	if page1.Matches[0].LineNumber != 105 || page1.Matches[len(page1.Matches)-1].LineNumber != 6 {
		t.Fatalf("backward page1 line range = %d..%d", page1.Matches[0].LineNumber, page1.Matches[len(page1.Matches)-1].LineNumber)
	}
	page2, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{
		Direction: "backward",
		Cursor:    page1.NextCursor,
		MaxBytes:  1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Matches) != 5 || page2.NextCursor != "" {
		t.Fatalf("backward page2 len=%d cursor=%q", len(page2.Matches), page2.NextCursor)
	}
	if page2.Matches[0].LineNumber != 5 || page2.Matches[4].LineNumber != 1 {
		t.Fatalf("backward page2 line range = %d..%d", page2.Matches[0].LineNumber, page2.Matches[4].LineNumber)
	}
}

func TestSearchFile_BackwardBoundariesCRLFAndLongChunkLine(t *testing.T) {
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "empty.log"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	empty, err := SearchFileWithOptions(context.Background(), run, "empty.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Matches) != 0 {
		t.Fatalf("empty backward matches = %+v", empty.Matches)
	}
	crlf := "needle first\r\nmid\r\nneedle last"
	if err := os.WriteFile(filepath.Join(run, "crlf.log"), []byte(crlf), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := SearchFileWithOptions(context.Background(), run, "crlf.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Matches) != 2 {
		t.Fatalf("crlf backward = %+v", out.Matches)
	}
	if out.Matches[0].LineNumber != 3 || out.Matches[0].Text != "needle last" || out.Matches[0].Truncated {
		t.Fatalf("crlf last line = %+v", out.Matches[0])
	}
	if out.Matches[1].LineNumber != 1 || out.Matches[1].Text != "needle first" || out.Matches[1].ByteOffset != 0 {
		t.Fatalf("crlf first line = %+v", out.Matches[1])
	}
	first, err := os.Create(filepath.Join(run, "long.log"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.WriteString(strings.Repeat("a", searchScanBlockBytes-10) + "needle" + strings.Repeat("b", 200) + "\nshort needle\n"); err != nil {
		first.Close()
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	long, err := SearchFileWithOptions(context.Background(), run, "long.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(long.Matches) != 2 || long.Matches[0].LineNumber != 2 || long.Matches[1].LineNumber != 1 {
		t.Fatalf("long chunk backward = %+v", long.Matches)
	}
	if !strings.Contains(long.Matches[1].Text, "needle") || len(long.Matches[1].Text) <= searchScanBlockBytes {
		t.Fatalf("long line text not fully returned: len=%d", len(long.Matches[1].Text))
	}
}

func TestSearchFile_BackwardTruncationAndCursor(t *testing.T) {
	run := t.TempDir()
	body := "first needle\nneedle-" + strings.Repeat("x", 200) + "\n"
	if err := os.WriteFile(filepath.Join(run, "big.log"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := SearchFileWithOptions(context.Background(), run, "big.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 32})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 1 || res.Matches[0].LineNumber != 2 || !res.Matches[0].Truncated || len(res.Matches[0].Text) > 32 {
		t.Fatalf("backward truncated page = %+v", res.Matches)
	}
	if res.NextCursor == "" {
		t.Fatal("expected backward continuation cursor")
	}
	res2, err := SearchFileWithOptions(context.Background(), run, "big.log", "needle", SearchOptions{
		Direction: "backward",
		Cursor:    res.NextCursor,
		MaxBytes:  32,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Matches) != 1 || res2.Matches[0].LineNumber != 1 || res2.Matches[0].Text != "first needle" {
		t.Fatalf("backward second page = %+v", res2.Matches)
	}
}

func TestSearchFile_DirectionValidationAndCrossDirectionCursor(t *testing.T) {
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte("needle one\nneedle two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Direction: "sideways", MaxBytes: 1024}); !errors.Is(err, ErrInvalidDirection) {
		t.Errorf("invalid direction err = %v, want ErrInvalidDirection", err)
	}
	fwd, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{MaxBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if fwd.NextCursor == "" {
		t.Fatal("expected forward cursor")
	}
	if _, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Direction: "backward", Cursor: fwd.NextCursor, MaxBytes: 1024}); !errors.Is(err, ErrInvalidCursor) {
		t.Errorf("forward cursor in backward search err = %v, want ErrInvalidCursor", err)
	}
	back, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if back.NextCursor == "" {
		t.Fatal("expected backward cursor")
	}
	if _, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Cursor: back.NextCursor, MaxBytes: 1024}); !errors.Is(err, ErrInvalidCursor) {
		t.Errorf("backward cursor in forward search err = %v, want ErrInvalidCursor", err)
	}
}

func TestSearchFile_BackwardFileChangedAndContainment(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	outside := filepath.Join(base, "outside.txt")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte("needle one\nneedle two\nneedle three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(run, "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := SearchFileWithOptions(context.Background(), run, "escape", "needle", SearchOptions{Direction: "backward", MaxBytes: 1024}); !errors.Is(err, ErrSymlinkEsc) {
		t.Errorf("backward symlink escape err = %v, want ErrSymlinkEsc", err)
	}
	page1, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{Direction: "backward", MaxBytes: 12})
	if err != nil {
		t.Fatal(err)
	}
	if page1.NextCursor == "" {
		t.Fatal("expected backward cursor")
	}
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte("needle one\nneedle two\nneedle three\nneedle four\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SearchFileWithOptions(context.Background(), run, "app.log", "needle", SearchOptions{
		Direction: "backward",
		Cursor:    page1.NextCursor,
		MaxBytes:  1024,
	}); !errors.Is(err, ErrFileChanged) {
		t.Errorf("backward changed file err = %v, want ErrFileChanged", err)
	}
}

func TestPreviewFileWithOptions_AroundWindow(t *testing.T) {
	run := t.TempDir()
	body := "line 1 alpha\nline 2 target needle here\nline 3 beta\nline 4 gamma\nline 5 delta\n"
	if err := os.WriteFile(filepath.Join(run, "app.log"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	around := int64(strings.Index(body, "line 2 target"))
	out, err := PreviewFileWithOptions(run, "app.log", PreviewOptions{MaxBytes: 64, Around: &around})
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != "around" || out.AroundOffset == nil {
		t.Fatalf("around preview = %+v", out)
	}
	if out.Bytes > 64 || out.Offset > around {
		t.Fatalf("around bounds offset=%d bytes=%d", out.Offset, out.Bytes)
	}
	if !strings.Contains(out.Content, "line 2 target needle here") {
		t.Fatalf("around content missing target line: %q", out.Content)
	}
	if *out.AroundOffset < 0 || *out.AroundOffset >= int64(len(out.Content)) {
		t.Fatalf("around_offset = %d content len=%d", *out.AroundOffset, len(out.Content))
	}
	if !strings.HasPrefix(out.Content[*out.AroundOffset:], "line 2 target needle here") {
		t.Fatalf("around_offset points to %q", out.Content[*out.AroundOffset:])
	}
	if out.Offset > 0 && out.Offset-1 < int64(len(body)) && body[out.Offset-1] != '\n' {
		t.Errorf("around window does not start at a line boundary: offset=%d", out.Offset)
	}
	if out.Offset == 0 || !out.Truncated {
		t.Errorf("expected truncated middle window: offset=%d truncated=%v", out.Offset, out.Truncated)
	}

	// The matching line wins over leading context when it would otherwise be
	// truncated even though it fits within the configured limit.
	prefix := "one\ntwo\n"
	targetLine := "target " + strings.Repeat("z", 23) + "\n"
	if err := os.WriteFile(filepath.Join(run, "tight.log"), []byte(prefix+targetLine+"tail\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tightAround := int64(len(prefix))
	tight, err := PreviewFileWithOptions(run, "tight.log", PreviewOptions{MaxBytes: 32, Around: &tightAround})
	if err != nil {
		t.Fatal(err)
	}
	if tight.Offset != tightAround || tight.AroundOffset == nil || *tight.AroundOffset != 0 {
		t.Fatalf("tight around window = %+v, want retry from target line", tight)
	}
	if !strings.Contains(tight.Content, "target "+strings.Repeat("z", 23)) {
		t.Fatalf("tight around content = %q", tight.Content)
	}

	// Target at BOF and middle of a very long line beyond the limit.
	longLine := "needle" + strings.Repeat("x", 200) + "\n"
	if err := os.WriteFile(filepath.Join(run, "long.log"), []byte(longLine), 0o644); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	long, err := PreviewFileWithOptions(run, "long.log", PreviewOptions{MaxBytes: 32, Around: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if long.Offset != 0 || long.Bytes != 32 || !long.Truncated || long.AroundOffset == nil || *long.AroundOffset != 0 {
		t.Fatalf("long around = %+v", long)
	}
}

func TestPreviewFileWithOptions_AroundContainment(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	outside := filepath.Join(base, "outside.log")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(run, "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	zero := int64(0)
	if _, err := PreviewFileWithOptions(run, "escape", PreviewOptions{MaxBytes: 64, Around: &zero}); !errors.Is(err, ErrSymlinkEsc) {
		t.Errorf("around symlink escape err = %v, want ErrSymlinkEsc", err)
	}
	neg := int64(-1)
	if _, err := PreviewFileWithOptions(run, "escape", PreviewOptions{MaxBytes: 64, Around: &neg}); err == nil {
		t.Error("negative around offset should error")
	}
}
