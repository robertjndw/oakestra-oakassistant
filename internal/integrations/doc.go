// Package integrations stores the outside services a workflow's steps send
// to and is the one client that sends to them.
//
// An integration is a KindHTTP API (base URL plus optional bearer, basic or
// header authentication) or a chat service's incoming webhook (KindSlack,
// KindMattermost, KindDiscord). Workflows refer to one by name, never by
// address or credential, so a template can neither move a request to
// another host nor read a secret. Store owns the integrations table; names
// are unique without regard to case. The one secret per row (token,
// password, header value, or a chat kind's whole webhook URL, which is
// itself the credential) is sealed with store.SecretBox under the
// associated data "integrations.secret:<id>". It is never returned:
// Integration only says HasSecret, and for the chat kinds BaseURL keeps the
// webhook's scheme and host alone. Input and Patch carry it as a Secret,
// which formats, logs and marshals as a placeholder. A stored secret is
// only reused for the same scheme, host and port and the same kind of
// authentication; Update asks for it again otherwise.
//
// Client.Do and Client.SendMessage read the integration by id afresh, so
// address and credential always come from the same row. Everything in a
// Request is treated as hostile: the path is decoded once per segment and
// refused when it holds a dot segment, an encoded slash, backslash or
// percent sign, a control character or anything that would make it an
// absolute or scheme-relative URL; the URL is then built from the checked
// segments and parsed back to prove it stays at the origin beneath the base
// path. Headers cannot set credentials, Host, framing or hop-by-hop
// headers. Redirects are returned, not followed, and proxy variables are
// ignored.
//
// The guard works at dial time on the address actually connected to: the
// client resolves the host itself and dials only approved IP literals, so a
// second lookup (DNS rebinding) cannot happen, and the default dialer
// checks the socket address once more. Loopback, private, CGNAT, unique
// local, documentation and reserved ranges, and the IPv4-mapped, NAT64,
// 6to4 and Teredo forms of them, are refused unless the integration allows
// private networks; link-local, cloud metadata, unspecified, multicast and
// broadcast addresses are refused always. Tests inject the resolver and the
// connect step (WithResolver, WithDialer); the guard stays between them.
//
// Every failure is an *Error with an Outcome: NotSent (safe to send
// again), Unknown (the request may have been carried out) or Answered (a
// status that is not success, with Status and RetryAfter). Its text is a
// sentence for people that names the integration but never a URL, a
// credential or the transport's own error. Answers are capped at
// MaxResponseBytes; a larger one is an error, not a cut. Among
// NotSent errors, ErrInvalidRequest and ErrAddressRefused need a person to
// change something; ErrNotRead (the store) and connection errors may pass.
//
// SendMessage builds each chat service's payload from plain text: Slack's
// &, < and > are escaped (defusing <!channel>, <!here>, <@U...> and
// <!subteam^...>) and plain mass mentions broken with a word joiner,
// Mattermost's @mentions (@all, @channel, @here, users) are broken the same
// way, and Discord gets allowed_mentions with an empty parse list. For Slack,
// Markdown headings, bold text and links are converted before the defusing;
// a link becomes its text with the address beside it, so a model cannot hide
// where it leads. Text is cut to the service's limit on a character boundary
// (MessageCut gives the length beforehand). Slack can report a
// failure with status 200 or a plain-text body; only "ok" or {"ok":true}
// count as posted.
package integrations
