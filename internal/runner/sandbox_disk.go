//go:build unix

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// maxWalkDepth bounds how deep the walk descends; it holds one descriptor
// per level. No honest tree nests this deep, and a deeper one counts as
// over the file cap, so its command runs in cleanup mode and can rm -rf it.
const maxWalkDepth = 512

// errWalkFull stops a walk once it has counted more than its file limit.
var errWalkFull = errors.New("walk: file limit reached")

// diskWalk sums what one sandbox walk saw.
type diskWalk struct {
	ctx      context.Context
	dev      uint64
	maxFiles int64
	bytes    int64
	files    int64
	// links remembers inodes with more than one name, so a hard-linked
	// file (pnpm's store, for one) is counted once, as du does.
	links map[uint64]struct{}
}

// sandboxUsage walks dir in this process, as the runner with the read
// capability Harden kept (withSandboxRead), and returns the allocated bytes
// (st_blocks, not the apparent size, so sparse files cost what they occupy)
// and the number of files and directories beneath it. It never follows a
// symlink and never leaves dir's filesystem: every directory is opened
// relative to its parent's descriptor with O_NOFOLLOW and checked to be a
// directory on the same device, so renaming a directory into a symlink
// mid-walk does not lead it elsewhere. Once more than maxFiles entries are
// counted it stops and reports maxFiles+1 with the bytes seen so far, which
// bounds the cost of a hostile tree. An entry that disappears during the
// walk is skipped: the command may be deleting while it is measured.
//
// No process of the sandbox user is involved, on purpose: a helper of that
// uid (du, say) would run outside the launcher's confinement while the
// commands are alive, and they could stop it or tamper with it.
func sandboxUsage(ctx context.Context, dir string, maxFiles int64) (bytes, files int64, err error) {
	err = withSandboxRead(func() error {
		bytes, files, err = walkSandbox(ctx, dir, maxFiles)
		return err
	})
	return bytes, files, err
}

func walkSandbox(ctx context.Context, dir string, maxFiles int64) (bytes, files int64, err error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, 0, fmt.Errorf("open %s: %w", dir, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return 0, 0, fmt.Errorf("stat %s: %w", dir, err)
	}
	w := &diskWalk{ctx: ctx, dev: uint64(st.Dev), maxFiles: maxFiles, bytes: st.Blocks * 512, links: map[uint64]struct{}{}}
	err = w.dir(fd, 0)
	switch {
	case errors.Is(err, errWalkFull):
		return w.bytes, maxFiles + 1, nil
	case err != nil:
		return 0, 0, err
	}
	return w.bytes, w.files, nil
}

// dir counts the entries of the directory open as fd and descends into
// its subdirectories. It takes ownership of fd.
func (w *diskWalk) dir(fd, depth int) error {
	f := os.NewFile(uintptr(fd), "")
	defer func() { _ = f.Close() }()
	for {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		names, err := f.Readdirnames(512)
		for _, name := range names {
			if err := w.entry(fd, name, depth); err != nil {
				return err
			}
		}
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("read directory: %w", err)
		}
	}
}

func (w *diskWalk) entry(parent int, name string, depth int) error {
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", name, err)
	}
	w.files++
	if w.files > w.maxFiles {
		return errWalkFull
	}
	isDir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	if !isDir && st.Nlink > 1 {
		if _, seen := w.links[uint64(st.Ino)]; seen {
			return nil
		}
		w.links[uint64(st.Ino)] = struct{}{}
	}
	w.bytes += st.Blocks * 512
	if !isDir || uint64(st.Dev) != w.dev {
		return nil
	}
	if depth >= maxWalkDepth {
		return errWalkFull
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		// Gone, or swapped for a file or symlink since the stat: the next
		// walk sees what is there now.
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return nil
		}
		return fmt.Errorf("open %s: %w", name, err)
	}
	var dst unix.Stat_t
	if err := unix.Fstat(fd, &dst); err != nil || uint64(dst.Dev) != w.dev || dst.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(fd)
		return nil
	}
	return w.dir(fd, depth+1)
}

// sandboxFree reports the space and inodes the filesystem holding dir has
// left for unprivileged writers; files is -1 when the filesystem does not
// count inodes (btrfs reports zero).
func sandboxFree(dir string) (bytes, files int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	files = -1
	if st.Files > 0 {
		files = int64(st.Ffree)
	}
	// f_bavail is in f_frsize units, which equals f_bsize on every
	// filesystem a job container is likely to sit on; f_frsize does not
	// exist on macOS, where this only runs in tests.
	return int64(st.Bavail) * int64(st.Bsize), files, nil
}
