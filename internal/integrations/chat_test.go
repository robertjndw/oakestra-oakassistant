package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestChatPayload(t *testing.T) {
	tests := []struct {
		name string
		kind Kind
		text string
		want map[string]any
	}{
		{"slack special sequences", KindSlack, "<!channel> <!here> <!everyone> <@U123> <!subteam^S1|ops> <https://evil.example|click> a&b",
			map[string]any{"text": "&lt;!channel&gt; &lt;!here&gt; &lt;!everyone&gt; &lt;@U123&gt; &lt;!subteam^S1|ops&gt; &lt;https://evil.example|click&gt; a&amp;b"}},
		{"slack plain mass mentions", KindSlack, "@channel @Here (@everyone) @bob mail@channel.example",
			map[string]any{"text": "@\u2060channel @\u2060Here (@\u2060everyone) @bob mail@channel.example"}},
		{"mattermost mentions", KindMattermost, "@all @channel @here @alice.b, hi\n@bob x@here.example",
			map[string]any{"text": "@\u2060all @\u2060channel @\u2060here @\u2060alice.b, hi\n@\u2060bob x@here.example"}},
		{"discord", KindDiscord, "@everyone <@123> <@&456> hi",
			map[string]any{"content": "@everyone <@123> <@&456> hi", "allowed_mentions": map[string]any{"parse": []any{}}}},
		{"control characters dropped", KindMattermost, "a\x00b\x1b[31mc\td\ne\u0085",
			map[string]any{"text": "ab[31mc\td\ne"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := chatPayload(tt.kind, tt.text)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("payload\n got %q\nwant %q", got, tt.want)
			}
		})
	}
	for _, empty := range []string{"", " \n\t", "\x00\x01"} {
		if _, err := chatPayload(KindSlack, empty); err == nil {
			t.Errorf("%q: empty message accepted", empty)
		}
	}
}

func TestChatLengthCaps(t *testing.T) {
	text := func(kind Kind, s string) string {
		raw, err := chatPayload(kind, s)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		key := "text"
		if kind == KindDiscord {
			key = "content"
		}
		s, ok := v[key].(string)
		if !ok {
			t.Fatalf("payload %s has no %s", raw, key)
		}
		return s
	}
	// Discord counts UTF-16 units; an emoji is two and must not be split.
	got := text(KindDiscord, strings.Repeat("a", 1998)+"😀😀")
	if !utf8.ValidString(got) || utf16Len(got) > discordMaxText || !strings.HasSuffix(got, "a…") {
		t.Fatalf("discord cap: %d units, tail %q", utf16Len(got), got[len(got)-8:])
	}
	if got := text(KindDiscord, strings.Repeat("a", 2000)); got != strings.Repeat("a", 2000) {
		t.Fatal("text at the limit was cut")
	}
	// Slack escapes are never split.
	got = text(KindSlack, strings.Repeat("&", slackMaxText))
	if utf16Len(got) > slackMaxText || !strings.HasSuffix(got, "&amp;…") {
		t.Fatalf("slack cap: %d units, tail %q", utf16Len(got), got[len(got)-10:])
	}
	got = text(KindMattermost, strings.Repeat("@all ", 5000))
	if utf16Len(got) > mattermostMaxText || strings.Count(got, "@") != strings.Count(got, "@\u2060") {
		t.Fatalf("mattermost cap: %d units or a mention survived", utf16Len(got))
	}
}

// chatSetup routes every address to one test server answering with h.
func chatSetup(t *testing.T, kind Kind, webhook string, h http.HandlerFunc) (*Client, Integration, *recorder) {
	t.Helper()
	s, c, rec, _ := setup(t, h)
	it := mustCreate(t, s, Input{Name: "chat", Kind: kind, Secret: Secret(webhook)})
	return c, it, rec
}

func answer(status int, ct, body string, hdr ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(hdr); i += 2 {
			w.Header().Set(hdr[i], hdr[i+1])
		}
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestSendMessage(t *testing.T) {
	const slackHook = "http://hooks.slack.test/services/T0/B0/XYZ?x=1"
	tests := []struct {
		name     string
		kind     Kind
		h        http.HandlerFunc
		outcome  Outcome // 0 means success
		cause    error
		code     string
		retry    time.Duration
		hideBody bool
	}{
		{"slack ok", KindSlack, answer(200, "text/html", "ok"), 0, nil, "", 0, false},
		{"slack workflow ok", KindSlack, answer(200, "application/json", `{"ok":true}`), 0, nil, "", 0, false},
		{"slack 200 with error text", KindSlack, answer(200, "text/plain", "invalid_token"), Answered, ErrRejected, "invalid_token", 0, false},
		{"slack 200 with json error", KindSlack, answer(200, "application/json", `{"ok":false,"error":"channel_is_archived"}`), Answered, ErrRejected, "channel_is_archived", 0, false},
		{"slack 200 with html", KindSlack, answer(200, "text/html", "<html>XYZ</html>"), Answered, ErrRejected, "", 0, true},
		{"slack 200 empty", KindSlack, answer(200, "", ""), Answered, ErrRejected, "", 0, false},
		{"slack 404 code", KindSlack, answer(404, "text/plain", "channel_not_found"), Answered, ErrStatus, "channel_not_found", 0, false},
		{"slack 429", KindSlack, answer(429, "text/plain", "rate_limited", "Retry-After", "30"), Answered, ErrStatus, "rate_limited", 30 * time.Second, false},
		{"slack 200 echoing a url segment", KindSlack, answer(200, "text/plain", "XYZ"), Answered, ErrRejected, "", 0, true},
		{"slack 403 echoing a url segment", KindSlack, answer(403, "text/plain", "XYZ"), Answered, ErrStatus, "", 0, true},
		{"slack 500 echoing the url", KindSlack, answer(500, "text/plain", "bad hook "+slackHook), Answered, ErrStatus, "", 0, true},
		{"mattermost ok", KindMattermost, answer(200, "text/plain", "ok"), 0, nil, "", 0, false},
		{"mattermost 400 json", KindMattermost, answer(400, "application/json", `{"id":"web.incoming_webhook.text.app_error","message":"XYZ"}`), Answered, ErrStatus, "", 0, true},
		{"discord 204", KindDiscord, answer(204, "", ""), 0, nil, "", 0, false},
		{"discord 429 body retry", KindDiscord, answer(429, "application/json", `{"message":"You are being rate limited.","retry_after":1.5,"global":false}`), Answered, ErrStatus, "", 1500 * time.Millisecond, false},
		{"discord 404 json", KindDiscord, answer(404, "application/json", `{"message":"Unknown Webhook","code":10015}`), Answered, ErrStatus, "", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, it, rec := chatSetup(t, tt.kind, slackHook, tt.h)
			err := c.SendMessage(t.Context(), it, "hello <!here>")
			if tt.outcome == 0 {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				e := wantErr(t, err, tt.outcome, tt.cause)
				if e.Code != tt.code || e.RetryAfter != tt.retry {
					t.Fatalf("code %q retry %v, want %q %v (%s)", e.Code, e.RetryAfter, tt.code, tt.retry, e.Error())
				}
				if tt.code != "" && !strings.Contains(e.Error(), tt.code) {
					t.Fatalf("message %q lacks the code", e.Error())
				}
				if tt.hideBody && (strings.Contains(e.Error(), "XYZ") || strings.Contains(e.Error(), "hooks.slack")) {
					t.Fatalf("message quotes the answer: %q", e.Error())
				}
			}
			req, body := rec.request()
			if req.Method != http.MethodPost || req.URL.Path != "/services/T0/B0/XYZ" || req.URL.RawQuery != "x=1" ||
				req.Host != "hooks.slack.test" || req.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("sent %s %s?%s to %s", req.Method, req.URL.Path, req.URL.RawQuery, req.Host)
			}
			if strings.Contains(string(body), "<!here>") {
				t.Fatalf("mention left intact: %s", body)
			}
		})
	}
}

// TestErrorsNeverLeakSecrets drives every failure path with credentials in
// the URL and headers and looks for them in all the ways an error might be
// printed or unwrapped.
func TestErrorsNeverLeakSecrets(t *testing.T) {
	const token = "TOKEN-a1b2c3"
	const hook = "http://hooks.example.test/services/T0/B0/" + token

	check := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected an error")
		}
		var parts []string
		for e := err; e != nil; e = errors.Unwrap(e) {
			parts = append(parts, e.Error(), fmt.Sprintf("%+v", e), fmt.Sprintf("%#v", e))
		}
		all := strings.Join(parts, "\n")
		if strings.Contains(all, token) || strings.Contains(all, "hooks.example.test") || strings.Contains(all, "/services/") {
			t.Fatalf("error leaks the secret:\n%s", all)
		}
	}
	handlers := map[string]http.HandlerFunc{
		"500 echo": answer(500, "text/plain", "failed "+hook+" Bearer "+token),
		"200 echo": answer(200, "text/plain", hook),
		"redirect": answer(302, "", "", "Location", hook),
		"too big":  answer(200, "text/plain", strings.Repeat(token, MaxResponseBytes/len(token)+1)),
		"hang up":  func(w http.ResponseWriter, _ *http.Request) { hangUp(w) },
	}
	for name, h := range handlers {
		t.Run(name, func(t *testing.T) {
			s, c, _, _ := setup(t, h)
			chat := mustCreate(t, s, Input{Name: "chat", Kind: KindSlack, Secret: hook})
			api := mustCreate(t, s, Input{Name: "api", Kind: KindHTTP, BaseURL: "http://api.example.test", Auth: AuthBearer, Secret: token})
			check(t, c.SendMessage(t.Context(), chat, "hi"))
			if name == "200 echo" {
				return // a plain success for an http integration
			}
			_, err := c.Do(t.Context(), api, Request{Method: http.MethodPost})
			check(t, err)
		})
	}
	t.Run("transport failures", func(t *testing.T) {
		s, _, _ := newStore(t)
		chat := mustCreate(t, s, Input{Name: "chat", Kind: KindMattermost, Secret: hook})
		for _, c := range []*Client{
			NewClient(s, WithResolver(func(context.Context, string) ([]netip.Addr, error) {
				return nil, errors.New("lookup hooks.example.test: no such host " + hook)
			})),
			NewClient(s, WithResolver((&fakeNet{}).resolve), WithDialer(func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("dial " + hook + ": refused")
			})),
			NewClient(s, WithResolver(func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
			})),
		} {
			check(t, c.SendMessage(t.Context(), chat, "hi"))
		}
	})
}

func TestSlackMarkdown(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"## Risks\n- **Auth**: see [#12](https://x.y/12) now", "*Risks*\n- *Auth*: see #12 (https://x.y/12) now"},
		{"# A **bold** [t](http://x.y/a_b) title ##", "*A bold t (http://x.y/a_b) title*"},
		{"![logo](https://x.y/l.png)", "logo (https://x.y/l.png)"},
		{"**see [a](https://x.y)**", "*see a (https://x.y)*"},
		{"`**kept** [a](https://x.y)` **not**", "`**kept** [a](https://x.y)` *not*"},
		{"```\n# kept\n**kept**\n```\n# not", "```\n# kept\n**kept**\n```\n*not*"},
		{"2 ** 3 ** 4, #12, *it*", "2 ** 3 ** 4, #12, *it*"},
		// Only http addresses, and nothing Slack would act on.
		{"[a](javascript:x) [b](<!channel>)", "[a](javascript:x) [b](&lt;!channel&gt;)"},
		{"[<!here>](https://x.y/a|b) **<@U1>**", "&lt;!here&gt; (https://x.y/a|b) *&lt;@U1&gt;*"},
		// The mention only appears once the link is converted.
		{"@[channel](https://x.y)", "@\u2060channel (https://x.y)"},
		{"[x](https://a&b)", "x (https://a&amp;b)"},
	} {
		if got := strings.Join(slackChunks(tc.in), ""); got != tc.want {
			t.Errorf("%q\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
	// A converted link at the limit goes as a whole.
	got := capText(slackChunks(strings.Repeat("a", 20)+"[text](https://x.y/long/path)"), 30)
	if got != strings.Repeat("a", 20)+ellipsis {
		t.Errorf("cut through a link: %q", got)
	}
}

func TestMessageCut(t *testing.T) {
	for _, tc := range []struct {
		kind Kind
		n    int
		want int
	}{{KindDiscord, 2000, 0}, {KindDiscord, 2001, 2000}, {KindMattermost, 16384, 16383}, {KindSlack, 40000, 0}, {KindSlack, 40001, 40000}, {KindHTTP, 9, 0}} {
		if got := MessageCut(tc.kind, strings.Repeat("a", tc.n)); got != tc.want {
			t.Errorf("%s, %d characters: %d, want %d", tc.kind, tc.n, got, tc.want)
		}
	}
}
