package forge

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"

	"github.com/robertjndw/oakestra-oakassistant/internal/store"
)

// ConnectionProblem says in plain words what is wrong with the connection
// itself when err is a connection-level failure: credentials rejected, the
// account suspended, the secret unreadable. Failures about one repository or about the
// network are not the connection's fault and report false.
func ConnectionProblem(err error) (string, bool) {
	switch {
	case errors.Is(err, store.ErrUnseal):
		return "The connection's stored credentials cannot be decrypted (was OAS_SECRET_KEY changed?). Open the connection and enter them again.", true
	case errors.Is(err, ErrUnauthorized):
		return "The forge rejected the connection's credentials. Open the connection and check them.", true
	case errors.Is(err, ErrSuspended):
		return "The forge reports the connection as suspended. Unsuspend it in its settings on the forge.", true
	case errors.Is(err, ErrUnknownKind):
		return "The connection's forge type is not supported by this server.", true
	case errors.Is(err, ErrUnusable):
		return "The connection's credentials cannot be used. Open the connection and enter them again.", true
	}
	return "", false
}

// PlainError turns any error of a forge call into one short sentence with a
// direction for fixing it. The raw error (URLs, response bodies, wrapped
// causes) never appears in it, so it is safe to store and show; log the
// error itself where it is produced.
func PlainError(err error) string {
	if rl, ok := AsRateLimit(err); ok {
		return "The forge is rate limiting this server until " + rl.RetryAt.UTC().Format("2006-01-02 15:04 UTC") + "; it retries by itself."
	}
	if msg, ok := ConnectionProblem(err); ok {
		return msg
	}
	switch {
	case errors.Is(err, ErrNotInstalled):
		return "The connection is not installed on the owner of this repository. Install it there and give it access to the repository."
	case errors.Is(err, ErrNotFound):
		return "The repository was not found or the connection cannot access it. Check the name and the connection's repository access."
	case errors.Is(err, ErrConflict):
		return "The branch changed on the forge after the bot read it, so its commit was not pushed. Nothing was overwritten; run it again to start from the new state."
	case errors.Is(err, ErrForbidden):
		return "The connection lacks a permission it needs on this repository. Check its permissions and accept any pending permission request."
	case errors.Is(err, context.Canceled):
		return "The check was interrupted, most likely because the server is shutting down; it retries by itself."
	case errors.Is(err, ErrUnavailable):
		return "The forge answered with a server error; it retries by itself."
	case errors.Is(err, context.DeadlineExceeded):
		return "The forge did not answer in time; it retries by itself."
	case isTransport(err):
		return "The forge could not be reached. Check the connection's base URL and this server's network access; it retries by itself."
	}
	return "Checking this repository failed for an unexpected reason. The server log has the details; it retries by itself."
}

func isTransport(err error) bool {
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
