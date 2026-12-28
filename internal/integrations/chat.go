package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Message limits per service, counted in UTF-16 code units, the unit the
// services' own limits use: Slack truncates text after 40,000 characters,
// Mattermost's default post size is 16,383 and Discord refuses content over
// 2,000.
const (
	slackMaxText      = 40000
	mattermostMaxText = 16383
	discordMaxText    = 2000
)

// wordJoiner is invisible and not part of a name to any chat service, so
// "@\u2060here" reads as @here but notifies nobody.
const wordJoiner = "\u2060"

const ellipsis = "…"

// SendMessage posts text to the chat integration in.ID through its incoming
// webhook. As with Do, only the id of in is used. The text is plain text:
// mentions that would notify people (everyone in a channel, a user, a
// group) are defused, and it is cut to the service's limit on a character
// boundary. Every error is an *Error.
func (c *Client) SendMessage(ctx context.Context, in Integration, text string) error {
	it, secret, err := c.store.open(ctx, in.ID)
	if err != nil {
		return openError(in, err)
	}
	if !it.Kind.IsChat() {
		return invalid(it, "is an HTTP service, which takes requests, not messages")
	}
	u, err := checkWebhookURL(string(secret))
	if err != nil {
		return invalid(it, "has a webhook URL that cannot be used any more; enter it again")
	}
	payload, err := chatPayload(it.Kind, text)
	if err != nil {
		return invalid(it, "cannot send that message: %s", err.Error())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return invalid(it, "cannot build the request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.send(ctx, it, req)
	var e *Error
	if errors.As(err, &e) && e.Outcome == Answered {
		e.Code = failureCode(resp)
		if e.Code != "" && strings.Contains(string(secret), e.Code) {
			// A service echoing part of the webhook URL must not put it
			// into a message people read.
			e.Code = ""
		}
		if e.RetryAfter == 0 && resp.Status == http.StatusTooManyRequests {
			e.RetryAfter = bodyRetryAfter(resp)
		}
		if e.Code != "" {
			e.msg = strings.TrimSuffix(e.msg, ".") + ": " + e.Code + "."
		}
		return e
	}
	if err != nil {
		return err
	}
	if it.Kind == KindSlack {
		return slackResult(it, resp, secret)
	}
	return nil
}

// slackResult checks a successful Slack answer. Slack answers "ok" as plain
// text when it posted; workflow webhooks answer {"ok":true}. Anything else
// with a success status is a failure Slack reported in the body.
func slackResult(it Integration, resp Response, secret []byte) error {
	body := strings.TrimSpace(string(resp.Body))
	if body == "ok" {
		return nil
	}
	var v struct {
		OK    *bool  `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(resp.Body, &v) == nil && v.OK != nil {
		if *v.OK {
			return nil
		}
		body = v.Error
	}
	e := newError(Answered, ErrRejected, "The service %q did not post the message", it.Name)
	e.Status = resp.Status
	e.Code = cleanCode(body)
	if e.Code != "" && strings.Contains(string(secret), e.Code) {
		e.Code = ""
	}
	if e.Code != "" {
		e.msg += ": " + e.Code
	}
	e.msg += "."
	return e
}

// failureCode reads a short failure code from an answer: Slack and
// Mattermost send it as plain text or JSON, Discord as JSON. Only a code
// that is a plain word survives, so nothing a service echoes (the URL, the
// message) reaches the error.
func failureCode(resp Response) string {
	if m, ok := resp.JSON.(map[string]any); ok {
		for _, k := range []string{"error", "id", "code"} {
			if s, ok := m[k].(string); ok {
				if c := cleanCode(s); c != "" {
					return c
				}
			}
		}
		return ""
	}
	return cleanCode(string(resp.Body))
}

// bodyRetryAfter reads Discord's retry_after (seconds) from a 429 body.
func bodyRetryAfter(resp Response) time.Duration {
	m, ok := resp.JSON.(map[string]any)
	if !ok {
		return 0
	}
	f, ok := m["retry_after"].(float64)
	if !ok || f <= 0 || f != f {
		return 0
	}
	return min(time.Duration(f*float64(time.Second)), maxRetryAfter)
}

func chatPayload(kind Kind, text string) ([]byte, error) {
	text = cleanText(text)
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("it is empty")
	}
	chunks, limit := chatChunks(kind, text)
	content := capText(chunks, limit)
	var v any
	switch kind {
	case KindSlack, KindMattermost:
		v = map[string]any{"text": content}
	case KindDiscord:
		// allowed_mentions with an empty parse list is Discord's own switch
		// for "notify nobody", covering @everyone, @here, users and roles
		// whatever the text says.
		v = map[string]any{
			"content":          content,
			"allowed_mentions": map[string]any{"parse": []string{}},
		}
	case KindHTTP:
		return nil, errors.New("it is not a chat service")
	default:
		return nil, errors.New("it is not a chat service")
	}
	return json.Marshal(v)
}

// chatChunks returns the cleaned text as chunks for capText and the
// service's limit; nil and 0 for a kind without messages.
func chatChunks(kind Kind, text string) (chunks []string, limit int) {
	switch kind {
	case KindSlack:
		return slackChunks(text), slackMaxText
	case KindMattermost:
		return defuseMentions(text, false), mattermostMaxText
	case KindDiscord:
		return chunksOf(text), discordMaxText
	case KindHTTP:
	}
	return nil, 0
}

// MessageCut is the length SendMessage would cut text to for kind, 0 when
// all of it fits. It calls no service.
func MessageCut(kind Kind, text string) int {
	chunks, limit := chatChunks(kind, cleanText(text))
	if chunksLen(chunks) > limit {
		return limit
	}
	return 0
}

// cleanText makes text valid UTF-8 without control characters other than
// line breaks and tabs.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// The output of a defuser is a list of chunks, each from one input
// character or, for Slack, a converted link or bold text; capText cuts
// between chunks, so an escape such as "&lt;", a defused "@\u2060" or an
// address is never split.

func chunksOf(s string) []string {
	out := make([]string, 0, len(s))
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

// markdownRe matches code spans (kept as they are), links or images to
// http(s) addresses, and bold text.
var (
	markdownRe = regexp.MustCompile("`[^`]+`|" + linkPattern + `|\*\*([^\s*](?:[^*]*[^\s*])?)\*\*`)
	linkRe     = regexp.MustCompile(linkPattern)
	headingRe  = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.+?)[ \t]*#*[ \t]*$`)
)

const linkPattern = `!?\[([^\[\]]+)\]\((https?://[^\s()<>]+)\)`

// maxWholeChunk bounds, in runes, a converted piece kept as one chunk.
// capText would drop a longer one whole, so it is left to be cut as text.
const maxWholeChunk = 2000

// slackMarkdown converts Markdown to Slack's markup: headings and **bold**
// become *bold*, code is left alone. A link becomes "text (address)" instead
// of Slack's <address|text>, because a model that read hostile input could
// hide a bad address behind the text. whole are the converted pieces, as
// ranges of runes of out.
func slackMarkdown(s string) (out string, whole [][2]int) {
	var b strings.Builder
	n := 0
	add := func(t string, keep bool) {
		l := utf8.RuneCountInString(t)
		if keep && l <= maxWholeChunk {
			whole = append(whole, [2]int{n, n + l})
		}
		b.WriteString(t)
		n += l
	}
	link := func(t string) string {
		return linkRe.ReplaceAllString(t, "$1 ($2)")
	}
	fenced := false
	for i, line := range strings.Split(s, "\n") {
		if i > 0 {
			add("\n", false)
		}
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			add(line, false)
			continue
		}
		if fenced {
			add(line, false)
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			add("*"+link(strings.ReplaceAll(m[1], "**", ""))+"*", true)
			continue
		}
		at := 0
		for _, m := range markdownRe.FindAllStringSubmatchIndex(line, -1) {
			add(line[at:m[0]], false)
			switch {
			case m[2] >= 0:
				add(link(line[m[0]:m[1]]), true)
			case m[6] >= 0:
				add("*"+link(line[m[6]:m[7]])+"*", true)
			default:
				add(line[m[0]:m[1]], false)
			}
			at = m[1]
		}
		add(line[at:], false)
	}
	return b.String(), whole
}

// slackChunks defuses after converting, since the conversion can produce a
// mention out of a link's text.
func slackChunks(s string) []string {
	s, whole := slackMarkdown(s)
	chunks := defuseSlack(s)
	out := make([]string, 0, len(chunks))
	at := 0
	for _, w := range whole {
		out = append(out, chunks[at:w[0]]...)
		out = append(out, strings.Join(chunks[w[0]:w[1]], ""))
		at = w[1]
	}
	return append(out, chunks[at:]...)
}

// defuseSlack escapes &, < and >, as Slack asks, which turns every special
// sequence (<!channel>, <!here>, <!everyone>, <@U123>, <!subteam^S1>, links
// with hidden targets) into plain text; plain-text mass mentions are broken
// as well.
func defuseSlack(s string) []string {
	out := defuseMentions(s, true)
	for i, c := range out {
		switch c {
		case "&":
			out[i] = "&amp;"
		case "<":
			out[i] = "&lt;"
		case ">":
			out[i] = "&gt;"
		}
	}
	return out
}

// massMentions are the words that notify a whole channel or team.
var massMentions = []string{"channel", "here", "everyone", "all", "group"}

// defuseMentions puts a word joiner after an @ that starts a mention: one
// not preceded by a letter or digit (so e-mail addresses stay intact) and
// followed by a name character. With massOnly only the mass mentions are
// broken, for services where a plain @name does not notify anyone.
func defuseMentions(s string, massOnly bool) []string {
	out := chunksOf(s)
	runes := []rune(s)
	for i, r := range runes {
		if r != '@' || i+1 >= len(runes) || !isNameRune(runes[i+1]) {
			continue
		}
		if i > 0 && (unicode.IsLetter(runes[i-1]) || unicode.IsDigit(runes[i-1])) {
			continue
		}
		if massOnly && !startsMass(runes[i+1:]) {
			continue
		}
		out[i] = "@" + wordJoiner
	}
	return out
}

func isNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.' || r == '-'
}

func startsMass(rest []rune) bool {
	end := 0
	for end < len(rest) && isNameRune(rest[end]) {
		end++
	}
	word := strings.ToLower(strings.TrimRight(string(rest[:end]), ".-"))
	return slices.Contains(massMentions, word)
}

// capText joins chunks up to limit UTF-16 code units, ending with an
// ellipsis when anything was left out.
func capText(chunks []string, limit int) string {
	var b strings.Builder
	if chunksLen(chunks) <= limit {
		for _, c := range chunks {
			b.WriteString(c)
		}
		return b.String()
	}
	budget := limit - utf16Len(ellipsis)
	used := 0
	for _, c := range chunks {
		n := utf16Len(c)
		if used+n > budget {
			break
		}
		b.WriteString(c)
		used += n
	}
	b.WriteString(ellipsis)
	return b.String()
}

func chunksLen(chunks []string) int {
	n := 0
	for _, c := range chunks {
		n += utf16Len(c)
	}
	return n
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
