//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSandboxUsage(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big"), make([]byte, 4<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		build     func(t *testing.T, dir string)
		maxFiles  int64
		files     int64
		minBytes  int64
		maxBytes  int64
		saturated bool
	}{
		{"empty", func(*testing.T, string) {}, 100, 0, 0, 64 << 10, false},
		{"allocated blocks, not apparent size", func(t *testing.T, dir string) {
			f, err := os.Create(filepath.Join(dir, "sparse"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if err := f.Truncate(1 << 30); err != nil {
				t.Fatal(err)
			}
		}, 100, 1, 0, 1 << 20, false},
		{"data counts", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, "a", "b", "data"), 2<<20)
		}, 100, 3, 2 << 20, 3 << 20, false},
		{"hard links count once", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, "one"), 2<<20)
			for _, n := range []string{"two", "three"} {
				if err := os.Link(filepath.Join(dir, "one"), filepath.Join(dir, n)); err != nil {
					t.Fatal(err)
				}
			}
		}, 100, 3, 2 << 20, 3 << 20, false},
		{"symlinks are not followed", func(t *testing.T, dir string) {
			if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "big"), filepath.Join(dir, "bigfile")); err != nil {
				t.Fatal(err)
			}
		}, 100, 2, 0, 64 << 10, false},
		{"stops past the file limit", func(t *testing.T, dir string) {
			for i := range 50 {
				mustWrite(t, filepath.Join(dir, "d", strings.Repeat("x", i+1)), 0)
			}
		}, 10, 11, 0, 1 << 20, true},
		{"too deep counts as full", func(t *testing.T, dir string) {
			// Relative to a descriptor per level: the full path passes PATH_MAX.
			fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY, 0)
			if err != nil {
				t.Fatal(err)
			}
			for range maxWalkDepth + 2 {
				if err := unix.Mkdirat(fd, "d", 0o755); err != nil {
					t.Fatal(err)
				}
				next, err := unix.Openat(fd, "d", unix.O_RDONLY|unix.O_DIRECTORY, 0)
				_ = unix.Close(fd)
				if err != nil {
					t.Fatal(err)
				}
				fd = next
			}
			_ = unix.Close(fd)
		}, 100000, 100001, 0, 1 << 30, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.build(t, dir)
			bytes, files, err := sandboxUsage(t.Context(), dir, tt.maxFiles)
			if err != nil {
				t.Fatal(err)
			}
			if files != tt.files {
				t.Errorf("files = %d, want %d", files, tt.files)
			}
			if !tt.saturated && (bytes < tt.minBytes || bytes > tt.maxBytes) {
				t.Errorf("bytes = %d, want between %d and %d", bytes, tt.minBytes, tt.maxBytes)
			}
		})
	}
}

func TestSandboxUsageRefusesASymlinkRoot(t *testing.T) {
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sandboxUsage(t.Context(), link, 100); err == nil {
		t.Error("walked through a symlinked root")
	}
}

func TestSandboxFree(t *testing.T) {
	bytes, files, err := sandboxFree(t.TempDir())
	if err != nil || bytes <= 0 || files == 0 {
		t.Errorf("sandboxFree = %d, %d, %v", bytes, files, err)
	}
}

func mustWrite(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}
