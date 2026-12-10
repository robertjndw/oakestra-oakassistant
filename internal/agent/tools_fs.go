package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// maxReadBytes caps what read_file returns in one call.
	maxReadBytes = 48 << 10
	// maxLineBytes caps one rendered line, so a minified bundle cannot eat
	// the whole budget of a call.
	maxLineBytes = 1000
	// defaultReadLines is how much read_file shows without an explicit range.
	defaultReadLines = 400
	maxListEntries   = 500
	defaultGrepHits  = 100
	maxGrepHits      = 500
	// maxGrepFileBytes bounds the files the Go fallback searches.
	maxGrepFileBytes = 2 << 20
)

type readFileArgs struct {
	Path      string  `json:"path"`
	StartLine flexInt `json:"start_line"`
	EndLine   flexInt `json:"end_line"`
}

func readFileTool(root Root) Tool {
	return newTool("read_file",
		fmt.Sprintf("Read a text file of the repository with line numbers. Without a range it returns the first %d lines; "+
			"use start_line and end_line (1-based, inclusive) to page through larger files. Output is capped at %d KiB per call.",
			defaultReadLines, maxReadBytes>>10),
		`{"type":"object","properties":{
			"path":{"type":"string","description":"File path relative to the repository root."},
			"start_line":{"type":"integer","minimum":1,"description":"First line to return."},
			"end_line":{"type":"integer","minimum":1,"description":"Last line to return."}},
		"required":["path"]}`,
		func(_ context.Context, a readFileArgs) (string, error) {
			if err := requireString("path", a.Path); err != nil {
				return "", err
			}
			abs, rel, err := root.Resolve(a.Path)
			if err != nil {
				return "", err
			}
			return readLines(abs, rel, int(a.StartLine), int(a.EndLine))
		})
}

func readLines(abs, rel string, start, end int) (string, error) {
	fi, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%s does not exist", rel)
		}
		return "", err
	}
	if fi.IsDir() {
		return "", fmt.Errorf("%s is a directory; use list_dir", rel)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", rel)
	}
	start = max(start, 1)
	if end <= 0 {
		end = start + defaultReadLines - 1
	}
	if end < start {
		return "", argErrorf("end_line %d is before start_line %d", end, start)
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReaderSize(f, 64<<10)
	if head, _ := br.Peek(8000); bytes.IndexByte(head, 0) >= 0 {
		return "", fmt.Errorf("%s looks like a binary file", rel)
	}

	var out strings.Builder
	line, shown := 0, 0
	for {
		text, ok, err := readLine(br)
		if err != nil && text == "" && !ok {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
		line++
		if line < start {
			continue
		}
		if line > end {
			fmt.Fprintf(&out, "[more lines follow; continue with start_line=%d]\n", line)
			break
		}
		fmt.Fprintf(&out, "%d\t%s\n", line, text)
		shown++
		if out.Len() >= maxReadBytes {
			fmt.Fprintf(&out, "[output cap reached; continue with start_line=%d]\n", line+1)
			break
		}
	}
	if shown == 0 {
		if line == 0 {
			return rel + " is empty", nil
		}
		return "", argErrorf("%s has only %d lines; start_line %d is past the end", rel, line, start)
	}
	return out.String(), nil
}

// readLine returns the next line without its terminator, cut at maxLineBytes.
func readLine(br *bufio.Reader) (text string, ok bool, err error) {
	var buf []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err != nil {
			return string(buf), false, err
		}
		if room := maxLineBytes - len(buf); room > 0 {
			buf = append(buf, chunk[:min(room, len(chunk))]...)
		}
		if !isPrefix {
			break
		}
	}
	s := cutValid(string(buf))
	if len(buf) >= maxLineBytes {
		s += " [line truncated]"
	}
	return s, true, nil
}

type listDirArgs struct {
	Path  string  `json:"path"`
	Depth flexInt `json:"depth"`
}

func listDirTool(root Root) Tool {
	return newTool("list_dir",
		"List a directory of the repository: names, with a trailing / for directories and the size of files. "+
			"depth 2 or 3 also lists subdirectories. The .git directory is hidden.",
		`{"type":"object","properties":{
			"path":{"type":"string","description":"Directory relative to the repository root; defaults to the root."},
			"depth":{"type":"integer","minimum":1,"maximum":3,"description":"How many levels to list, default 1."}}}`,
		func(_ context.Context, a listDirArgs) (string, error) {
			abs, rel, err := root.Resolve(a.Path)
			if err != nil {
				return "", err
			}
			fi, err := os.Stat(abs)
			if err != nil {
				return "", fmt.Errorf("%s does not exist", rel)
			}
			if !fi.IsDir() {
				return "", fmt.Errorf("%s is a file; use read_file", rel)
			}
			depth := min(max(int(a.Depth), 1), 3)
			var out strings.Builder
			count := 0
			var walk func(dir, prefix string, level int) bool
			walk = func(dir, prefix string, level int) bool {
				entries, err := os.ReadDir(dir)
				if err != nil {
					fmt.Fprintf(&out, "%s[unreadable: %v]\n", prefix, err)
					return true
				}
				for _, e := range entries {
					if e.Name() == ".git" {
						continue
					}
					if count >= maxListEntries {
						fmt.Fprintf(&out, "[listing cut at %d entries; list a subdirectory]\n", maxListEntries)
						return false
					}
					count++
					switch {
					case e.Type()&fs.ModeSymlink != 0:
						fmt.Fprintf(&out, "%s%s (symlink)\n", prefix, e.Name())
					case e.IsDir():
						fmt.Fprintf(&out, "%s%s/\n", prefix, e.Name())
						if level < depth && !walk(filepath.Join(dir, e.Name()), prefix+"  ", level+1) {
							return false
						}
					default:
						size := int64(-1)
						if info, err := e.Info(); err == nil {
							size = info.Size()
						}
						fmt.Fprintf(&out, "%s%s (%d bytes)\n", prefix, e.Name(), size)
					}
				}
				return true
			}
			walk(abs, "", 1)
			if out.Len() == 0 {
				return rel + " is empty", nil
			}
			return out.String(), nil
		})
}

type grepArgs struct {
	Pattern    string   `json:"pattern"`
	Path       string   `json:"path"`
	Glob       string   `json:"glob"`
	IgnoreCase flexBool `json:"ignore_case"`
	MaxResults flexInt  `json:"max_results"`
}

// grepTool searches with ripgrep when rgPath is set and with a Go fallback
// otherwise. The runner image ships ripgrep; the fallback keeps local runs
// and tests independent of it.
func grepTool(root Root, rgPath string) Tool {
	return newTool("grep",
		"Search file contents with a regular expression and return matching lines as path:line:text. "+
			"Restrict the search with path (a file or directory) and glob (for example *.go). Binary files, .git and symlinks are skipped.",
		fmt.Sprintf(`{"type":"object","properties":{
			"pattern":{"type":"string","description":"Regular expression."},
			"path":{"type":"string","description":"File or directory relative to the repository root; defaults to the root."},
			"glob":{"type":"string","description":"Only search files whose name matches, for example *.go."},
			"ignore_case":{"type":"boolean"},
			"max_results":{"type":"integer","minimum":1,"maximum":%d,"description":"Default %d."}},
		"required":["pattern"]}`, maxGrepHits, defaultGrepHits),
		func(ctx context.Context, a grepArgs) (string, error) {
			if err := requireString("pattern", a.Pattern); err != nil {
				return "", err
			}
			_, rel, err := root.Resolve(a.Path)
			if err != nil {
				return "", err
			}
			limit := int(a.MaxResults)
			if limit <= 0 {
				limit = defaultGrepHits
			}
			limit = min(limit, maxGrepHits)
			var lines []string
			if rgPath != "" {
				lines, err = grepRipgrep(ctx, rgPath, root, rel, a, limit)
			} else {
				lines, err = grepGo(ctx, root, rel, a, limit)
			}
			if err != nil {
				return "", err
			}
			if len(lines) == 0 {
				return "no matches", nil
			}
			out := strings.Join(lines, "\n")
			if len(lines) >= limit {
				out += fmt.Sprintf("\n[stopped at %d matches; narrow the pattern or path]", limit)
			}
			return out, nil
		})
}

func grepRipgrep(ctx context.Context, rg string, root Root, rel string, a grepArgs, limit int) ([]string, error) {
	args := []string{"--no-config", "--line-number", "--no-heading", "--with-filename", "--color", "never",
		"--max-columns", "300", "--max-columns-preview", "--hidden", "--glob", "!.git", "--max-filesize", "2M"}
	if a.IgnoreCase {
		args = append(args, "--ignore-case")
	}
	if a.Glob != "" {
		args = append(args, "--glob", a.Glob)
	}
	args = append(args, "-e", a.Pattern, "--", rel)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, rg, args...)
	cmd.Dir = root.Dir()
	cmd.Env = ScrubEnv(os.Environ(), nil)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var lines []string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		lines = append(lines, strings.TrimPrefix(sc.Text(), "./"))
		if len(lines) >= limit {
			cancel()
			break
		}
	}
	werr := cmd.Wait()
	if len(lines) >= limit {
		return lines, nil
	}
	var ee *exec.ExitError
	if errors.As(werr, &ee) && ee.ExitCode() == 1 {
		return nil, nil // no matches
	}
	if werr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, argErrorf("grep failed: %s", preview(stderr.String(), 300))
	}
	return lines, nil
}

func grepGo(ctx context.Context, root Root, rel string, a grepArgs, limit int) ([]string, error) {
	expr := a.Pattern
	if a.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, argErrorf("invalid regular expression: %v", err)
	}
	if a.Glob != "" {
		if _, err := path.Match(a.Glob, "x"); err != nil {
			return nil, argErrorf("invalid glob: %v", err)
		}
	}
	var lines []string
	errDone := errors.New("limit reached")
	start := filepath.Join(root.Dir(), filepath.FromSlash(rel))
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil //nolint:nilerr // unreadable entries are skipped, like ripgrep does
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		// Symlinks are never followed: a link may point out of the checkout.
		if !d.Type().IsRegular() {
			return nil
		}
		relFile, err := filepath.Rel(root.Dir(), p)
		if err != nil {
			return nil //nolint:nilerr // cannot happen for a walk below root
		}
		relFile = filepath.ToSlash(relFile)
		if a.Glob != "" {
			okName, _ := path.Match(a.Glob, d.Name())
			okPath, _ := path.Match(a.Glob, relFile)
			if !okName && !okPath {
				return nil
			}
		}
		if info, err := d.Info(); err != nil || info.Size() > maxGrepFileBytes {
			return nil //nolint:nilerr // oversized or vanished files are skipped
		}
		hits, err := grepFile(p, relFile, re, limit-len(lines))
		if err != nil {
			return nil //nolint:nilerr // unreadable file, skip
		}
		lines = append(lines, hits...)
		if len(lines) >= limit {
			return errDone
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDone) {
		return nil, err
	}
	return lines, nil
}

func grepFile(abs, rel string, re *regexp.Regexp, room int) ([]string, error) {
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReaderSize(f, 64<<10)
	if head, _ := br.Peek(8000); bytes.IndexByte(head, 0) >= 0 {
		return nil, nil
	}
	var hits []string
	for n := 1; len(hits) < room; n++ {
		text, _, err := readLine(br)
		if err != nil {
			break
		}
		if re.MatchString(text) {
			hits = append(hits, fmt.Sprintf("%s:%d:%s", rel, n, preview(text, 300)))
		}
	}
	return hits, nil
}

// lookupRipgrep returns the path of rg or "".
func lookupRipgrep() string {
	p, err := exec.LookPath("rg")
	if err != nil {
		return ""
	}
	return p
}
