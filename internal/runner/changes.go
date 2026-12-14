//go:build unix

package runner

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/robertjndw/oakestra-oakassistant/internal/agent"
	"github.com/robertjndw/oakestra-oakassistant/internal/jobapi"
)

// Caps on what an editing job hands over. A job that passes one ends as
// incomplete instead of uploading part of its work.
const (
	// MaxChangeFileBytes is the largest single file; the edit tools refuse
	// to write more, so only a command can produce one.
	MaxChangeFileBytes = agent.MaxEditFileBytes
	// MaxChangeTotalBytes bounds all contents together, which keeps the
	// request under jobapi.MaxChangesBytes after base64.
	MaxChangeTotalBytes = 4 << 20
	// maxChangeWalkEntries bounds the files and directories the walk
	// looks at outside ignored directories. A repository that large is
	// beyond what these jobs are for, and a tree a command filled with
	// files nobody ignores must not keep the runner busy.
	maxChangeWalkEntries = 200_000
	// maxEOLBlobBytes bounds a committed file read back to tell whether
	// the checkout converted its line endings.
	maxEOLBlobBytes = 4 << 20
)

// workTree is the tree an editing job changed.
type workTree struct {
	// dir is its root.
	dir string
	// sandbox is set when dir is the sandbox user's copy: the walk then
	// needs the read capability and trusts nothing it finds.
	sandbox *Sandbox
}

// changesError is a reason the changes cannot be handed over, worded for
// the person who reads the job's error.
type changesError struct{ msg string }

func (e *changesError) Error() string { return e.msg }

func refuse(format string, a ...any) error { return &changesError{msg: fmt.Sprintf(format, a...)} }

// baseEntry is one path of the commit the job started from.
type baseEntry struct {
	// mode is git's: 100644, 100755, 120000 (symbolic link) or 160000
	// (submodule).
	mode string
	sha  string
	size int64
}

const (
	gitModeLink      = "120000"
	gitModeSubmodule = "160000"
)

// collectChanges returns every file of tree that differs from the commit
// checked out in checkout, the runner's own clone.
//
// What the commit holds comes from that clone (git ls-tree), never from
// the tree's .git: in the sandbox the commands can rewrite it, and a
// change list computed against a moved HEAD or a doctored index would
// leave out files that differ, so the commit would not be the tree the
// tests ran on. In the sandbox case the clone's work files are untouched
// and its .git is the runner's; with in-process edit tools the tree is
// the clone, whose .git those tools cannot reach.
//
// The tree itself is read by this process and only as data: no git and no
// other program runs against it, every directory and file is opened
// relative to its parent with O_NOFOLLOW (a link is never followed, not
// even one that stays inside), only regular files are read, each through
// a size cap, and in the sandbox only files that user owns, so a hard
// link to somebody else's file is not picked up with the read capability.
// Ignored files are left out by the tree's own .gitignore files, parsed
// here (see parseIgnore); untracked files a command left behind and
// nobody ignores do count, as they would for git status.
//
// A file whose line endings the checkout converted (eol=crlf in
// .gitattributes) is not a change, and when such a file was edited its
// content goes back with the line endings the commit has.
func collectChanges(ctx context.Context, checkout string, tree workTree, headSHA string, maxFiles int) (jobapi.ChangeSet, error) {
	if maxFiles <= 0 {
		maxFiles = jobapi.DefaultMaxChangedFiles
	}
	g := gitRunner{dir: checkout}
	out, err := g.run(ctx, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return jobapi.ChangeSet{}, err
	}
	base := strings.TrimSpace(out)
	if headSHA != "" && base != headSHA {
		return jobapi.ChangeSet{}, fmt.Errorf("the checkout is at %s, not at the job's commit %s", base, headSHA)
	}
	c := &collector{ctx: ctx, base: map[string]baseEntry{}, parents: map[string]struct{}{}, seen: map[string]struct{}{},
		maxFiles: maxFiles, owner: -1}
	if err := c.loadBase(ctx, g); err != nil {
		return jobapi.ChangeSet{}, err
	}
	walk := func() error { return c.walk(tree.dir) }
	if tree.sandbox != nil {
		c.owner = int64(tree.sandbox.Credential.Uid)
		// Reaped after every command already; collecting while something
		// of that user still ran would be a race with it.
		agent.KillUser(int(tree.sandbox.Credential.Uid))
		err = withSandboxRead(walk)
	} else {
		err = walk()
	}
	if err != nil {
		return jobapi.ChangeSet{}, err
	}
	if err := c.deleted(); err != nil {
		return jobapi.ChangeSet{}, err
	}
	if err := c.restoreLineEndings(ctx, g); err != nil {
		return jobapi.ChangeSet{}, err
	}
	slices.SortFunc(c.files, func(a, b jobapi.FileChange) int { return strings.Compare(a.Path, b.Path) })
	return jobapi.ChangeSet{BaseSHA: base, Files: c.files}, nil
}

type collector struct {
	ctx  context.Context
	base map[string]baseEntry
	// parents are the directories that hold a committed path, which the
	// walk enters even when a .gitignore names them: a committed file
	// stays tracked whatever ignores it.
	parents map[string]struct{}
	seen    map[string]struct{}
	// owner is the uid every file and directory must belong to, -1 for
	// any.
	owner    int64
	dev      uint64
	maxFiles int
	entries  int
	files    []jobapi.FileChange
	total    int
}

// loadBase lists the commit's files from the runner's clone.
func (c *collector) loadBase(ctx context.Context, g gitRunner) error {
	out, err := g.run(ctx, nil, "ls-tree", "-r", "-l", "-z", "--full-tree", "HEAD")
	if err != nil {
		return err
	}
	for rec := range strings.SplitSeq(out, "\x00") {
		if rec == "" {
			continue
		}
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			return fmt.Errorf("unexpected git ls-tree line %q", rec)
		}
		e := baseEntry{mode: f[0], sha: f[2]}
		if f[1] == "blob" {
			if e.size, err = strconv.ParseInt(f[3], 10, 64); err != nil {
				return fmt.Errorf("unexpected git ls-tree line %q", rec)
			}
		}
		c.base[name] = e
		for dir := parentDir(name); dir != ""; dir = parentDir(dir) {
			if _, ok := c.parents[dir]; ok {
				break
			}
			c.parents[dir] = struct{}{}
		}
	}
	return nil
}

func parentDir(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return ""
	}
	return p[:i]
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

const openNoFollow = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC

func (c *collector) walk(root string) error {
	fd, err := unix.Open(root, openNoFollow|unix.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("open the working tree: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return fmt.Errorf("stat the working tree: %w", err)
	}
	if c.owner >= 0 && int64(st.Uid) != c.owner {
		_ = unix.Close(fd)
		return errors.New("the working tree does not belong to the sandbox user")
	}
	c.dev = uint64(st.Dev)
	return c.dir(fd, "", 0, false, nil)
}

// dir examines the directory open as fd, whose path in the tree is rel,
// and takes ownership of fd. inIgnored is true below a directory a
// .gitignore names, where only committed paths matter.
func (c *collector) dir(fd int, rel string, depth int, inIgnored bool, stack []*ignoreFile) error {
	f := os.NewFile(uintptr(fd), rel)
	defer func() { _ = f.Close() }()
	if !inIgnored {
		rules, err := c.ignoreFile(fd, rel)
		if err != nil {
			return err
		}
		if rules != nil {
			// A copy, so sibling directories do not share the slot.
			stack = append(slices.Clip(stack), rules)
		}
	}
	for {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		names, err := f.Readdirnames(512)
		for _, name := range names {
			if err := c.entry(fd, rel, name, depth, inIgnored, stack); err != nil {
				return err
			}
		}
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("read the directory %q: %w", rel, err)
		}
	}
}

// ignoreFile reads the .gitignore of the directory open as fd, nil when
// it has none. A .gitignore that is not a regular file has no say, as in
// git.
func (c *collector) ignoreFile(fd int, rel string) (*ignoreFile, error) {
	raw, st, err := c.read(fd, ".gitignore", maxIgnoreFileBytes)
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ELOOP), errors.Is(err, errNotRegular):
		return nil, nil
	case errors.Is(err, errTooLarge):
		return nil, refuse("%q is %d KiB, too large to be read as an ignore file (at most %d KiB)",
			joinRel(rel, ".gitignore"), st.Size>>10, maxIgnoreFileBytes>>10)
	case err != nil:
		return nil, fmt.Errorf("read %q: %w", joinRel(rel, ".gitignore"), err)
	}
	return parseIgnore(rel, raw), nil
}

var (
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("larger than the cap")
	errForeign    = errors.New("not owned by the sandbox user")
)

// open opens name in the directory parent as a regular file, never
// through a link, and checks whose it is.
func (c *collector) open(parent int, name string) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(parent, name, openNoFollow, 0)
	if err != nil {
		return nil, st, err
	}
	f := os.NewFile(uintptr(fd), name)
	if err := unix.Fstat(fd, &st); err != nil {
		_ = f.Close()
		return nil, st, err
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		err = errNotRegular
	case c.owner >= 0 && int64(st.Uid) != c.owner:
		err = errForeign
	}
	if err != nil {
		_ = f.Close()
		return nil, st, err
	}
	return f, st, nil
}

// read returns the content of a regular file of at most limit bytes. The
// cap holds for what is actually read, whatever the size said.
func (c *collector) read(parent int, name string, limit int64) ([]byte, unix.Stat_t, error) {
	f, st, err := c.open(parent, name)
	if err != nil {
		return nil, st, err
	}
	defer func() { _ = f.Close() }()
	if st.Size > limit {
		return nil, st, errTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, st, err
	}
	if int64(len(raw)) > limit {
		st.Size = int64(len(raw))
		return nil, st, errTooLarge
	}
	return raw, st, nil
}

func (c *collector) entry(parent int, dir, name string, depth int, inIgnored bool, stack []*ignoreFile) error {
	rel := joinRel(dir, name)
	if strings.EqualFold(name, ".git") {
		// The tree's own .git is not part of it. Any other one makes its
		// directory a repository of its own, which cannot be committed as
		// files.
		if dir != "" && !inIgnored {
			return refuse("%q holds a git repository of its own (a submodule or a clone); only plain files can be committed", dir)
		}
		return nil
	}
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return fmt.Errorf("stat %q: %w", rel, err)
	}
	c.entries++
	if c.entries > maxChangeWalkEntries {
		return refuse("the working tree holds more than %d files and directories that no .gitignore covers; "+
			"the changes cannot be collected from a tree that large", maxChangeWalkEntries)
	}
	b, tracked := c.base[rel]
	if tracked && b.mode == gitModeSubmodule {
		// A submodule is another repository's commit; nothing below it is
		// this repository's to change.
		return nil
	}
	skip := func(isDir bool) bool { return inIgnored || ignored(stack, rel, isDir) }
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		// A committed file that became a directory is left unseen, so it
		// counts as deleted, and what the directory holds as added.
		_, holdsTracked := c.parents[rel]
		ign := skip(true)
		if ign && !holdsTracked {
			return nil
		}
		return c.subdir(parent, name, rel, depth, ign, stack)
	case unix.S_IFREG:
		if !tracked {
			if skip(false) {
				return nil
			}
			return c.add(parent, name, rel, nil)
		}
		c.seen[rel] = struct{}{}
		return c.add(parent, name, rel, &b)
	case unix.S_IFLNK:
		if tracked && b.mode == gitModeLink {
			c.seen[rel] = struct{}{}
			same, err := c.sameLink(parent, name, b)
			if err != nil {
				return fmt.Errorf("read the link %q: %w", rel, err)
			}
			if same {
				return nil
			}
			return refuse("the symbolic link %q was changed; only regular files can be committed", rel)
		}
		if !tracked && skip(false) {
			return nil
		}
		return refuse("%q is a symbolic link; only regular files can be committed", rel)
	default:
		if skip(false) {
			return nil
		}
		return refuse("%q is not a regular file (a device, socket or pipe); only regular files can be committed", rel)
	}
}

func (c *collector) subdir(parent int, name, rel string, depth int, inIgnored bool, stack []*ignoreFile) error {
	if depth >= maxWalkDepth {
		return refuse("the directory %q is nested more than %d levels deep", rel, maxWalkDepth)
	}
	fd, err := unix.Openat(parent, name, openNoFollow|unix.O_DIRECTORY, 0)
	if err != nil {
		return fmt.Errorf("open the directory %q: %w", rel, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return fmt.Errorf("stat the directory %q: %w", rel, err)
	}
	if uint64(st.Dev) != c.dev {
		// Another filesystem mounted into the tree is not the repository.
		_ = unix.Close(fd)
		return nil
	}
	if c.owner >= 0 && int64(st.Uid) != c.owner {
		_ = unix.Close(fd)
		return refuse("the directory %q does not belong to the sandbox user", rel)
	}
	return c.dir(fd, rel, depth+1, inIgnored, stack)
}

// sameLink reports whether a link still points where the commit says.
func (c *collector) sameLink(parent int, name string, b baseEntry) (bool, error) {
	buf := make([]byte, b.size+1)
	n, err := unix.Readlinkat(parent, name, buf)
	if err != nil {
		return false, err
	}
	if int64(n) != b.size {
		return false, nil
	}
	h, err := blobHasher(b.sha, int64(n))
	if err != nil {
		return false, err
	}
	_, _ = h.Write(buf[:n])
	return hex.EncodeToString(h.Sum(nil)) == b.sha, nil
}

// blobHasher starts the object id of a blob of size bytes, in the hash
// the repository uses (its ids tell which).
func blobHasher(like string, size int64) (hash.Hash, error) {
	var h hash.Hash
	switch len(like) {
	case sha1.Size * 2:
		// Git's object ids, compared with ones git computed itself; a
		// collision would only hide a change the job's own code made.
		h = sha1.New()
	case sha256.Size * 2:
		h = sha256.New()
	default:
		return nil, fmt.Errorf("unexpected git object id %q", like)
	}
	_, _ = fmt.Fprintf(h, "blob %d\x00", size)
	return h, nil
}

// add compares a regular file with the commit (b is nil for a file the
// commit does not have) and records it when it differs.
func (c *collector) add(parent int, name, rel string, b *baseEntry) error {
	f, st, err := c.open(parent, name)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case errors.Is(err, errForeign):
		return refuse("%q does not belong to the sandbox user", rel)
	case err != nil:
		return fmt.Errorf("open %q: %w", rel, err)
	}
	defer func() { _ = f.Close() }()
	mode := jobapi.ModeFile
	if st.Mode&0o111 != 0 {
		mode = jobapi.ModeExecutable
	}
	if b != nil && b.mode != gitModeLink {
		same, err := sameContent(f, st.Size, *b)
		if err != nil {
			return fmt.Errorf("read %q: %w", rel, err)
		}
		if same && mode == b.mode {
			return nil
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("read %q: %w", rel, err)
		}
	}
	if err := jobapi.CheckChangePath(rel); err != nil {
		return refuse("the changed file %q cannot be committed: %v", rel, err)
	}
	if len(c.files) >= c.maxFiles {
		return c.tooMany()
	}
	if st.Size > MaxChangeFileBytes {
		return refuse("%q is %d KiB, more than the %d KiB a job may change per file", rel, st.Size>>10, MaxChangeFileBytes>>10)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxChangeFileBytes+1))
	if err != nil {
		return fmt.Errorf("read %q: %w", rel, err)
	}
	if len(raw) > MaxChangeFileBytes {
		return refuse("%q is larger than the %d KiB a job may change per file", rel, MaxChangeFileBytes>>10)
	}
	if c.total += len(raw); c.total > MaxChangeTotalBytes {
		return refuse("the changed files are larger than %d MiB together, the most a job may change", MaxChangeTotalBytes>>20)
	}
	c.files = append(c.files, jobapi.FileChange{Path: rel, Mode: mode, Content: raw})
	return nil
}

func (c *collector) tooMany() error {
	names := make([]string, 0, 5)
	for _, f := range c.files[:min(len(c.files), 5)] {
		names = append(names, strconv.Quote(f.Path))
	}
	return refuse("more than %d files were changed, added or deleted, the most this job may change (among them %s). "+
		"Files that tests or builds leave behind count unless a .gitignore covers them", c.maxFiles, strings.Join(names, ", "))
}

// sameContent reports whether the file is the committed blob, as it is or
// with the line endings the checkout may have converted (LF in the
// commit, CRLF in the tree). It reads at most the file's size and keeps
// nothing in memory, since an unchanged file may be of any size.
func sameContent(f *os.File, size int64, b baseEntry) (bool, error) {
	if size < b.size {
		return false, nil
	}
	h, err := blobHasher(b.sha, b.size)
	if err != nil {
		return false, err
	}
	var w io.Writer = h
	if size > b.size {
		w = &crlfStripper{w: h}
	}
	if _, err := io.Copy(w, io.LimitReader(f, size)); err != nil {
		return false, err
	}
	if s, ok := w.(*crlfStripper); ok {
		s.flush()
		if s.written != b.size {
			return false, nil
		}
	}
	return hex.EncodeToString(h.Sum(nil)) == b.sha, nil
}

// crlfStripper passes what is written to it on with every CRLF turned
// into LF.
type crlfStripper struct {
	w       io.Writer
	pending bool // a CR is held back until the next byte shows what it is
	written int64
}

func (s *crlfStripper) Write(p []byte) (int, error) {
	out := make([]byte, 0, len(p)+1)
	for _, ch := range p {
		if s.pending {
			s.pending = false
			if ch != '\n' {
				out = append(out, '\r')
			}
		}
		if ch == '\r' {
			s.pending = true
			continue
		}
		out = append(out, ch)
	}
	s.written += int64(len(out))
	if _, err := s.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *crlfStripper) flush() {
	if s.pending {
		s.pending = false
		s.written++
		_, _ = s.w.Write([]byte{'\r'})
	}
}

// deleted records the committed files the walk did not find.
func (c *collector) deleted() error {
	for rel, b := range c.base {
		if _, ok := c.seen[rel]; ok || b.mode == gitModeSubmodule {
			continue
		}
		if err := jobapi.CheckChangePath(rel); err != nil {
			return refuse("the deleted file %q cannot be committed: %v", rel, err)
		}
		if len(c.files) >= c.maxFiles {
			return c.tooMany()
		}
		c.files = append(c.files, jobapi.FileChange{Path: rel, Deleted: true})
	}
	return nil
}

// restoreLineEndings gives an edited file the commit's line endings back
// when the checkout had converted them: the commit has no CR at all and
// the tree's file ends every line with CRLF. Uploaded as it is, such a
// file would change every line. The committed blob comes from the
// runner's clone.
func (c *collector) restoreLineEndings(ctx context.Context, g gitRunner) error {
	for i, f := range c.files {
		b, tracked := c.base[f.Path]
		if f.Deleted || !tracked || b.mode == gitModeLink || b.size > maxEOLBlobBytes || !allCRLF(f.Content) {
			continue
		}
		blob, err := g.run(ctx, nil, "cat-file", "blob", b.sha)
		if err != nil {
			return err
		}
		if !strings.Contains(blob, "\r") {
			c.files[i].Content = bytes.ReplaceAll(f.Content, []byte("\r\n"), []byte("\n"))
		}
	}
	return nil
}

// allCRLF reports whether content has line breaks and every one is CRLF.
func allCRLF(content []byte) bool {
	n := bytes.Count(content, []byte("\n"))
	return n > 0 && n == bytes.Count(content, []byte("\r\n"))
}
