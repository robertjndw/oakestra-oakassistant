package jobapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Client is the runner's side of the job API. It starts with the start
// token from the environment and switches to the session token that Spec
// returns; the start token works for nothing else and only once.
type Client struct {
	base string
	http *http.Client

	mu    sync.Mutex
	token string
}

// NewClient returns a client for job id on the server at publicURL. hc
// may be nil.
func NewClient(publicURL, jobID, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	return &Client{base: JobURL(publicURL, jobID), token: token, http: hc}
}

// LLMBaseURL is the OpenAI base URL of the job's LLM proxy.
func (c *Client) LLMBaseURL() string { return c.base + RouteLLM }

// StatusError is a non-2xx answer of the job API.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("job api: HTTP %d: %s", e.Status, e.Message)
}

// Spec fetches the job spec, once: it trades the start token for the
// session token, which the client keeps and uses from then on. The
// returned spec no longer carries the session token; Token has it.
func (c *Client) Spec(ctx context.Context) (Spec, error) {
	var s Spec
	if err := c.do(ctx, http.MethodGet, RouteSpec, nil, &s); err != nil {
		return Spec{}, err
	}
	if s.SessionToken == "" {
		return Spec{}, errors.New("job api: the spec carries no session token")
	}
	c.mu.Lock()
	c.token = s.SessionToken
	c.mu.Unlock()
	s.SessionToken = ""
	return s, nil
}

// Token is the token the client sends now: the session token after Spec.
// The runner hands it to its LLM client and scrubs it from command
// output; it is never put into an environment or a file.
func (c *Client) Token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

// PostResult delivers the result. It retries transport failures and 5xx
// answers a few times, because a lost result costs a whole agent run.
func (c *Client) PostResult(ctx context.Context, r ResultEnvelope) error {
	return c.postRetrying(ctx, RouteResult, r)
}

// PostChanges delivers the files an editing job changed, before its
// result and at most once per attempt. It retries like PostResult: the
// change set is the agent run's whole output.
func (c *Client) PostChanges(ctx context.Context, cs ChangeSet) error {
	if cs.Files == nil {
		// An empty change set is still a list on the wire, not null.
		cs.Files = []FileChange{}
	}
	return c.postRetrying(ctx, RouteChanges, cs)
}

func (c *Client) postRetrying(ctx context.Context, route string, body any) error {
	var err error
	for attempt := range 4 {
		err = c.do(ctx, http.MethodPost, route, body, nil)
		if se, ok := errors.AsType[*StatusError](err); err == nil || (ok && se.Status < 500) {
			return err
		}
		if ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		}
	}
	return err
}

// PostEvent sends one progress line. Failures are not worth more than a
// log line on the runner, so callers usually ignore the error.
func (c *Client) PostEvent(ctx context.Context, msg string) error {
	return c.do(ctx, http.MethodPost, RouteEvents, Event{Message: msg}, nil)
}

func (c *Client) do(ctx context.Context, method, route string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+route, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token())
	req.Header.Set("Accept", "application/json")
	req.Header.Set(HeaderCapabilities, strings.Join(Capabilities, ","))
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("job api: %s %s: %w", method, route, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("job api: read %s: %w", route, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var env struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
			msg = env.Error.Message
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &StatusError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("job api: decode %s: %w", route, err)
		}
	}
	return nil
}
