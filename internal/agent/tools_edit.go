package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MaxEditFileBytes is the largest file the edit tools read or write. It is
// the size a job may hand over per changed file, so the model is told at
// the edit, not after its last step, that a file is too large.
const MaxEditFileBytes = 512 << 10

type editFileArgs struct {
	Path    string  `json:"path"`
	OldText string  `json:"old_text"`
	NewText *string `json:"new_text"`
}

func editFileTool(root Root) Tool {
	return newTool("edit_file",
		"Replace one piece of text in an existing file. old_text must occur exactly once in the file, character for character "+
			"including indentation; add surrounding lines until it is unique. Call it once per place you change.",
		`{"type":"object","properties":{
			"path":{"type":"string","description":"File path relative to the repository root."},
			"old_text":{"type":"string","description":"The exact text to replace. It must occur once in the file."},
			"new_text":{"type":"string","description":"The text that replaces it; empty removes old_text."}},
		"required":["path","old_text","new_text"]}`,
		func(_ context.Context, a editFileArgs) (string, error) {
			if err := requireString("path", a.Path); err != nil {
				return "", err
			}
			if a.OldText == "" {
				return "", argErrorf("old_text is empty; give the exact text to replace, or use write_file to write a whole file")
			}
			if a.NewText == nil {
				return "", argErrorf("missing required argument %q (an empty string removes old_text)", "new_text")
			}
			abs, rel, err := root.ResolveWrite(a.Path)
			if err != nil {
				return "", err
			}
			old, err := readEditable(abs, rel)
			if err != nil {
				return "", err
			}
			from, to := a.OldText, *a.NewText
			n := strings.Count(old, from)
			if n == 0 && strings.Contains(old, "\r\n") && !strings.Contains(from, "\r") {
				// The file has Windows line endings and the model, which
				// read it line by line, wrote plain ones.
				from, to = strings.ReplaceAll(from, "\n", "\r\n"), strings.ReplaceAll(to, "\n", "\r\n")
				n = strings.Count(old, from)
			}
			switch {
			case n == 0:
				return "", fmt.Errorf("old_text was not found in %s. It must match the file exactly, including spaces, tabs and line breaks; "+
					"read the lines again with read_file and copy them without the line numbers", rel)
			case n > 1:
				return "", fmt.Errorf("old_text occurs %d times in %s; add surrounding lines so that it matches exactly one place", n, rel)
			case from == to:
				return "", argErrorf("old_text and new_text are the same; nothing to change")
			}
			at := strings.Index(old, from)
			updated := old[:at] + to + old[at+len(from):]
			if len(updated) > MaxEditFileBytes {
				return "", fmt.Errorf("%s would grow past %d KiB, the largest file a job can change", rel, MaxEditFileBytes>>10)
			}
			if _, err := writeRegular(abs, rel, []byte(updated)); err != nil {
				return "", err
			}
			line := 1 + strings.Count(old[:at], "\n")
			return fmt.Sprintf("edited %s: %s at line %d replaced by %s", rel, countLines(from), line, countLines(to)), nil
		})
}

type writeFileArgs struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

func writeFileTool(root Root) Tool {
	return newTool("write_file",
		"Create a file, or replace the whole content of an existing one. Missing directories are created. "+
			"To change part of an existing file use edit_file instead.",
		`{"type":"object","properties":{
			"path":{"type":"string","description":"File path relative to the repository root."},
			"content":{"type":"string","description":"The complete new content of the file."}},
		"required":["path","content"]}`,
		func(_ context.Context, a writeFileArgs) (string, error) {
			if err := requireString("path", a.Path); err != nil {
				return "", err
			}
			if a.Content == nil {
				return "", argErrorf("missing required argument %q", "content")
			}
			if len(*a.Content) > MaxEditFileBytes {
				return "", fmt.Errorf("content is %d KiB, more than the %d KiB a job can change per file", len(*a.Content)>>10, MaxEditFileBytes>>10)
			}
			abs, rel, err := root.ResolveWrite(a.Path)
			if err != nil {
				return "", err
			}
			created, err := writeRegular(abs, rel, []byte(*a.Content))
			if err != nil {
				return "", err
			}
			verb := "replaced"
			if created {
				verb = "created"
			}
			return fmt.Sprintf("%s %s (%s)", verb, rel, countLines(*a.Content)), nil
		})
}

type deleteFileArgs struct {
	Path string `json:"path"`
}

func deleteFileTool(root Root) Tool {
	return newTool("delete_file",
		"Delete one file of the repository.",
		`{"type":"object","properties":{
			"path":{"type":"string","description":"File path relative to the repository root."}},
		"required":["path"]}`,
		func(_ context.Context, a deleteFileArgs) (string, error) {
			if err := requireString("path", a.Path); err != nil {
				return "", err
			}
			abs, rel, err := root.ResolveWrite(a.Path)
			if err != nil {
				return "", err
			}
			fi, err := os.Lstat(abs)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return "", fmt.Errorf("%s does not exist", rel)
			case err != nil:
				return "", fmt.Errorf("delete %s: %w", rel, plainPathError(err))
			case fi.IsDir():
				return "", fmt.Errorf("%s is a directory; delete its files one by one", rel)
			case !fi.Mode().IsRegular():
				return "", fmt.Errorf("%s is not a regular file", rel)
			}
			if err := os.Remove(abs); err != nil {
				return "", fmt.Errorf("delete %s: %w", rel, plainPathError(err))
			}
			return "deleted " + rel, nil
		})
}

// readEditable reads a text file for edit_file without following a link in
// its last component; ResolveWrite already refused links on the way.
func readEditable(abs, rel string) (string, error) {
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%s does not exist; use write_file to create it", rel)
		}
		return "", fmt.Errorf("read %s: %w", rel, plainPathError(err))
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	switch {
	case err != nil:
		return "", fmt.Errorf("read %s: %w", rel, plainPathError(err))
	case fi.IsDir():
		return "", fmt.Errorf("%s is a directory", rel)
	case !fi.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file", rel)
	case fi.Size() > MaxEditFileBytes:
		return "", fmt.Errorf("%s is %d KiB, more than the %d KiB a job can change per file", rel, fi.Size()>>10, MaxEditFileBytes>>10)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxEditFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", rel, plainPathError(err))
	}
	if len(raw) > MaxEditFileBytes {
		return "", fmt.Errorf("%s is larger than the %d KiB a job can change per file", rel, MaxEditFileBytes>>10)
	}
	if bytes.IndexByte(raw[:min(len(raw), 8000)], 0) >= 0 {
		return "", fmt.Errorf("%s looks like a binary file and cannot be edited", rel)
	}
	return string(raw), nil
}

// writeRegular writes data to abs, which must be a regular file or not
// exist yet. An existing file keeps its mode, so a script stays
// executable. O_NOFOLLOW makes the kernel refuse a link in the last
// component even if one appeared after ResolveWrite looked.
func writeRegular(abs, rel string, data []byte) (created bool, err error) {
	fi, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		created = true
	case err != nil:
		return false, fmt.Errorf("write %s: %w", rel, plainPathError(err))
	case fi.IsDir():
		return false, fmt.Errorf("%s is a directory", rel)
	case !fi.Mode().IsRegular():
		return false, fmt.Errorf("%s is not a regular file", rel)
	}
	flags := os.O_WRONLY | os.O_TRUNC | syscall.O_NOFOLLOW
	if created {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return false, fmt.Errorf("create the directory of %s: %w", rel, plainPathError(err))
		}
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(abs, flags, 0o644)
	if err != nil {
		return false, fmt.Errorf("write %s: %w", rel, plainPathError(err))
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("write %s: %w", rel, plainPathError(err))
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("write %s: %w", rel, plainPathError(err))
	}
	return created, nil
}

// plainPathError drops the absolute path an *fs.PathError carries, which
// tells the model nothing and shows where the checkout lives.
func plainPathError(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	return err
}

func countLines(s string) string {
	n := strings.Count(s, "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		n++
	}
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}
