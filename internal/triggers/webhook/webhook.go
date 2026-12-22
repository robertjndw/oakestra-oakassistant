package webhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/triggers"
	"github.com/robertjndw/oakestra-oakassistant/internal/workflow"
)

// Event is the name of the trigger's event.
const Event = workflow.EventWebhookReceived

// Limits of a call. The body cap and the rate limits apply before the
// database is asked anything.
const (
	MaxBody = 256 << 10
	// MaxDepth bounds how deeply a body's JSON may nest.
	MaxDepth = 32
	// MinSecret is the shortest secret an admin may set.
	MinSecret = 24
	// MaxSecret bounds a secret, which is compared on every call.
	MaxSecret = 512
	// maxDeliveryID caps the delivery id a caller sends; longer ones are
	// cut before they are hashed and stored.
	maxDeliveryID = 200
	// PerIDRate and PerIDBurst limit the calls to one address. GlobalRate
	// and GlobalBurst limit, all together, the calls to addresses that have
	// not accepted a call yet. All are per second.
	PerIDRate   = 1.0
	PerIDBurst  = 20
	GlobalRate  = 20.0
	GlobalBurst = 200
	// maxTracked bounds the addresses the per-address limit remembers.
	maxTracked = 10000
)

// PathPrefix is where the public listener serves webhooks: POST
// /hooks/{id}.
const PathPrefix = "/hooks/"

// idRe is what a public id may look like; anything else is not looked up.
var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,100}$`)

// Webhook is the trigger an outside service calls at its address with the
// shared secret.
type Webhook struct{}

var (
	_ triggers.Trigger   = Webhook{}
	_ triggers.Addressed = Webhook{}
	_ triggers.Secretive = Webhook{}
)

// CheckInputs implements triggers.Trigger; the trigger has no inputs.
func (Webhook) CheckInputs(map[string]any) []triggers.Problem { return nil }

// Path implements triggers.Addressed.
func (Webhook) Path(id string) string { return PathPrefix + id }

// MinSecret implements triggers.Secretive.
func (Webhook) MinSecret() int { return MinSecret }

// MaxSecret implements triggers.Secretive.
func (Webhook) MaxSecret() int { return MaxSecret }

// Manual implements triggers.Trigger: an admin's sample body stands in for
// a call, so a dry run sees what a real call would bring.
func (Webhook) Manual(m triggers.ManualStart) (map[string]any, []triggers.Problem) {
	raw, err := json.Marshal(m.Body)
	if err != nil {
		return nil, []triggers.Problem{{Field: "body", Message: "The sample body is not JSON."}}
	}
	if len(raw) > MaxBody {
		return nil, []triggers.Problem{{Field: "body", Message: fmt.Sprintf("The sample body may be at most %d KiB.", MaxBody>>10)}}
	}
	body, err := decodeBody(raw)
	if err != nil {
		return nil, []triggers.Problem{{Field: "body", Message: err.Error()}}
	}
	return fields(body, m.Now, "manual"), nil
}

func fields(body any, at time.Time, delivery string) map[string]any {
	f := map[string]any{"body": body, "received_at": at.UTC().Format(time.RFC3339)}
	if delivery != "" {
		f["delivery"] = delivery
	}
	return f
}

// Block is the catalog entry and implementation of webhook.received.
func Block() triggers.Block {
	return triggers.Block{Impl: Webhook{}, Event: workflow.EventType{
		Name: Event, Title: "Webhook", Category: workflow.CategoryGeneral, Icon: "webhook", Source: workflow.SourceWebhook, NeedsID: true,
		TriggerSummary: "Starts when another service sends a request.",
		Description: "An outside service calls POST /hooks/<address> on the public address with a JSON body of at most 256 KiB, " +
			"authenticated with the trigger's secret as Authorization: Bearer or as an X-Hub-Signature-256 HMAC of the body. " +
			"A delivery id header (X-GitHub-Delivery, Idempotency-Key or X-Delivery-ID) keeps a repeated call from starting a second run. " +
			"Until an admin sets the secret, every call is refused.",
		Fields: []workflow.Output{
			{Name: "body", Type: workflow.TypeData, Description: "The call's JSON body: data from outside, usable as text, a number or a boolean, never as a login, label, branch or repository."},
			{Name: "received_at", Type: workflow.TypeString, Description: "When the call came, in RFC 3339 (UTC)."},
			{Name: "delivery", Type: workflow.TypeString, Description: "The delivery id the caller sent, missing when it sent none."},
		},
	}}
}

// Handler serves POST /hooks/{id}.
type Handler struct {
	host   triggers.Host
	now    func() time.Time
	log    *slog.Logger
	global *bucket
	mu     sync.Mutex
	perID  map[string]*bucket
	// proven holds the buckets of addresses that took a call with the right
	// secret. They are exempt from the global limit, so a flood of made-up
	// addresses cannot shut out the webhooks in use.
	proven map[string]*bucket
	// dummy is compared against when no trigger has the id, so an unknown
	// address costs what a known one does.
	dummy []byte
}

// NewHandler returns the handler of the public route; now is nil for
// time.Now.
func NewHandler(host triggers.Host, now func() time.Time, logger *slog.Logger) *Handler {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	d := make([]byte, 32)
	_, _ = rand.Read(d)
	return &Handler{host: host, now: now, log: logger, global: newBucket(GlobalRate, GlobalBurst, now()),
		perID: map[string]*bucket{}, proven: map[string]*bucket{}, dummy: d}
}

// Error bodies. Every refusal of one kind reads the same whatever the
// cause, so a caller learns nothing about which workflow, if any, is there.
const (
	msgNotFound   = "no webhook at this address"
	msgAuth       = "the credential does not match"
	msgTooLarge   = "the body is larger than 256 KiB"
	msgRate       = "too many calls; retry later"
	msgBadBody    = "the body must be JSON"
	msgCapped     = "the workflow has as many runs going as it may; retry later"
	msgDeep       = "the body's JSON nests too deeply"
	msgUnavailble = "the call could not be accepted now; retry later"
)

func reply(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": msg})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		id = strings.TrimPrefix(r.URL.Path, PathPrefix)
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		reply(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	if wait, ok := h.allow(id); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		reply(w, http.StatusTooManyRequests, msgRate)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			reply(w, http.StatusRequestEntityTooLarge, msgTooLarge)
			return
		}
		reply(w, http.StatusBadRequest, msgBadBody)
		return
	}
	var hook triggers.Hook
	found := false
	if idRe.MatchString(id) {
		hook, err = h.host.Hook(r.Context(), id)
		switch {
		case err == nil:
			found = true
		case !errors.Is(err, triggers.ErrNotFound):
			h.log.WarnContext(r.Context(), "webhook: cannot look up the address", "err", err)
			reply(w, http.StatusServiceUnavailable, msgUnavailble)
			return
		}
	}
	secret := h.dummy
	if found {
		secret = hook.Secret
	}
	authed := authenticate(r, raw, secret)
	if !found {
		reply(w, http.StatusNotFound, msgNotFound)
		return
	}
	if !authed {
		reply(w, http.StatusUnauthorized, msgAuth)
		return
	}
	h.prove(id)
	body, err := decodeBody(raw)
	if err != nil {
		if errors.Is(err, errTooDeep) {
			reply(w, http.StatusBadRequest, msgDeep)
			return
		}
		reply(w, http.StatusBadRequest, msgBadBody)
		return
	}
	delivery, scope := deliveryOf(r)
	res, err := h.host.Start(r.Context(), triggers.Start{
		WorkflowID: hook.WorkflowID, TriggerKey: hook.TriggerKey, Event: Event, Scope: scope,
		Fields: fields(body, h.now(), delivery), Automatic: true,
	})
	if capped, ok := errors.AsType[*triggers.CappedError](err); ok {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(capped.RetryAfter.Seconds())))))
		reply(w, http.StatusTooManyRequests, msgCapped)
		return
	}
	if errors.Is(err, triggers.ErrNotFound) {
		reply(w, http.StatusNotFound, msgNotFound)
		return
	}
	if err != nil {
		h.log.WarnContext(r.Context(), "webhook: cannot start a run", "workflow", hook.WorkflowID, "err", err)
		reply(w, http.StatusServiceUnavailable, msgUnavailble)
		return
	}
	h.log.InfoContext(r.Context(), "webhook: call accepted", "workflow", hook.WorkflowID, "trigger", hook.TriggerKey, "result", res.Status)
	// Started, repeated and skipped calls all answer alike: the call was
	// taken, and a sender that retries a repeated delivery gets the same.
	reply(w, http.StatusAccepted, "accepted")
}

// authenticate accepts the secret as a bearer token or as the HMAC-SHA256
// of the raw body in X-Hub-Signature-256 ("sha256=<hex>"). Both compare in
// constant time; the bearer token is hashed first so its length does not
// show either.
func authenticate(r *http.Request, raw, secret []byte) bool {
	if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" {
		got, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(sig), "sha256="))
		mac := hmac.New(sha256.New, secret)
		mac.Write(raw)
		want := mac.Sum(nil)
		return err == nil && hmac.Equal(got, want)
	}
	auth := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		// Hash anyway, so a call without a credential takes the time of one
		// with a wrong one.
		a, b := sha256.Sum256(secret), sha256.Sum256(nil)
		_ = subtle.ConstantTimeCompare(a[:], b[:])
		return false
	}
	a, b := sha256.Sum256([]byte(strings.TrimSpace(token))), sha256.Sum256(secret)
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

var errTooDeep = errors.New("the body's JSON nests too deeply")

// decodeBody reads a body as JSON within MaxDepth; an empty body is null.
func decodeBody(raw []byte) (any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("the body must be JSON")
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
				if depth > MaxDepth {
					return nil, errTooDeep
				}
			default:
				depth--
			}
		}
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, errors.New("the body must be JSON")
	}
	if dec.More() {
		return nil, errors.New("the body must be one JSON value")
	}
	return v, nil
}

// deliveryOf is the caller's delivery id, cut to a bound, and the dedupe
// scope of the call: the id's hash, or a fresh one when there is none, so
// every call without one starts its own run.
func deliveryOf(r *http.Request) (delivery, scope string) {
	for _, h := range []string{"X-GitHub-Delivery", "Idempotency-Key", "X-Delivery-ID"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			if len(v) > maxDeliveryID {
				v = v[:maxDeliveryID]
			}
			sum := sha256.Sum256([]byte(v))
			return strings.ToValidUTF8(v, ""), "delivery:" + hex.EncodeToString(sum[:])
		}
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "", "call:" + hex.EncodeToString(b)
}

// prove exempts an address from the global limit. Its own bucket moves
// along, so its first accepted call does not refill it.
func (h *Handler) prove(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.proven[id]; ok || len(h.proven) >= maxTracked {
		return
	}
	b, ok := h.perID[id]
	if !ok {
		b = newBucket(PerIDRate, PerIDBurst, h.now())
	}
	delete(h.perID, id)
	h.proven[id] = b
}

// allow takes a token from the global bucket and from the address's own
// (only its own for a proven address);
// it reports how long to wait when either is empty. The addresses are
// remembered up to maxTracked: past that, idle ones are forgotten, and when
// none is idle the newcomers share one bucket.
func (h *Handler) allow(id string) (time.Duration, bool) {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if b, ok := h.proven[id]; ok {
		return b.take(now)
	}
	if wait, ok := h.global.take(now); !ok {
		return wait, false
	}
	key := id
	if len(key) > 100 {
		key = key[:100]
	}
	b, ok := h.perID[key]
	if !ok {
		if len(h.perID) >= maxTracked {
			for k, x := range h.perID {
				if x.idle(now) {
					delete(h.perID, k)
				}
			}
		}
		if len(h.perID) >= maxTracked {
			key = ""
		}
		if b, ok = h.perID[key]; !ok {
			b = newBucket(PerIDRate, PerIDBurst, now)
			h.perID[key] = b
		}
	}
	return b.take(now)
}

// bucket is a token bucket.
type bucket struct {
	rate, burst, tokens float64
	last                time.Time
}

func newBucket(rate float64, burst int, now time.Time) *bucket {
	return &bucket{rate: rate, burst: float64(burst), tokens: float64(burst), last: now}
}

func (b *bucket) refill(now time.Time) {
	if el := now.Sub(b.last).Seconds(); el > 0 {
		b.tokens = math.Min(b.burst, b.tokens+el*b.rate)
		b.last = now
	}
}

func (b *bucket) take(now time.Time) (time.Duration, bool) {
	b.refill(now)
	if b.tokens >= 1 {
		b.tokens--
		return 0, true
	}
	return time.Duration((1 - b.tokens) / b.rate * float64(time.Second)), false
}

// idle reports whether the bucket is full again, so forgetting it changes
// nothing.
func (b *bucket) idle(now time.Time) bool {
	b.refill(now)
	return b.tokens >= b.burst
}
