package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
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
		return invalid(it, "is an http integration, which takes requests, not messages")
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
	e := newError(Answered, ErrRejected, "Integration %q did not post the message", it.Name)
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
	var v any
	switch kind {
	case KindSlack:
		v = map[string]any{"text": capText(defuseSlack(text), slackMaxText)}
	case KindMattermost:
		v = map[string]any{"text": capText(defuseMentions(text, false), mattermostMaxText)}
	case KindDiscord:
		// allowed_mentions with an empty parse list is Discord's own switch
		// for "notify nobody", covering @everyone, @here, users and roles
		// whatever the text says.
		v = map[string]any{
			"content":          capText(chunksOf(text), discordMaxText),
			"allowed_mentions": map[string]any{"parse": []string{}},
		}
	case KindHTTP:
		return nil, errors.New("it is not a chat integration")
	default:
		return nil, errors.New("it is not a chat integration")
	}
	return json.Marshal(v)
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
// character; capText cuts between chunks, so an escape such as "&lt;" or a
// defused "@\u2060" is never split.

func chunksOf(s string) []string {
	out := make([]string, 0, len(s))
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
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
	total := 0
	for _, c := range chunks {
		total += utf16Len(c)
	}
	var b strings.Builder
	if total <= limit {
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
