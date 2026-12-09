package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// headTail keeps the first head and last tail bytes written to it. Command
// output is most useful at its beginning (what started) and its end (what
// failed), so the middle is what gets dropped.
type headTail struct {
	head, tail int
	first      []byte
	last       []byte
	dropped    int64
}

func newHeadTail(head, tail int) *headTail { return &headTail{head: head, tail: tail} }

func (h *headTail) Write(p []byte) (int, error) {
	n := len(p)
	if room := h.head - len(h.first); room > 0 {
		take := min(room, len(p))
		h.first = append(h.first, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	h.last = append(h.last, p...)
	if over := len(h.last) - h.tail; over > 0 {
		h.dropped += int64(over)
		h.last = append(h.last[:0], h.last[over:]...)
	}
	return n, nil
}

func (h *headTail) String() string {
	if h.dropped == 0 {
		return strings.ToValidUTF8(string(h.first)+string(h.last), "?")
	}
	return strings.ToValidUTF8(string(h.first), "?") +
		fmt.Sprintf("\n[... %d bytes omitted ...]\n", h.dropped) +
		strings.ToValidUTF8(string(h.last), "?")
}

// shorten cuts s to about max bytes, keeping its beginning and end.
func shorten(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	head := maxBytes * 2 / 3
	tail := maxBytes - head
	return cutValid(s[:head]) + fmt.Sprintf("\n[... %d bytes omitted ...]\n", len(s)-head-tail) + cutValidStart(s[len(s)-tail:])
}

// cutValid drops a trailing partial UTF-8 sequence.
func cutValid(s string) string {
	for i := 0; i < utf8.UTFMax && s != ""; i++ {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

// cutValidStart drops a leading partial UTF-8 sequence.
func cutValidStart(s string) string {
	for i := 0; i < utf8.UTFMax && s != ""; i++ {
		r, size := utf8.DecodeRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break
		}
		s = s[1:]
	}
	return s
}

// preview is a one-line, length-capped rendering for transcripts and logs.
func preview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return cutValid(s[:n]) + "..."
}
