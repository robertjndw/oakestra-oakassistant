// Package auth checks dashboard tokens for the admin API.
//
// The addon has no key to verify the dashboard's JWTs, so Introspector
// replays the token to the system manager: GET {OAS_AUTH_URL}/user/{sub},
// with sub read from the unverified payload. The system manager answers 200
// only for a valid token whose identity is that user, and the returned name
// must equal sub. A user whose roles include "Admin" is an admin
// (Organization_Admin is not). 5xx and network failures are "unavailable"
// (the API answers 503, the client retries); any other non-200 means an
// invalid token (401).
//
// Results are cached for 60 seconds keyed by the sha256 of the token; the
// token itself is never stored or logged.
//
// OAS_ADMIN_AUTH=none skips all of this and treats every request as
// DevUser, an admin named "dev". It exists for tests and local runs, and
// config refuses it on an admin listener that is not loopback unless
// OAS_ADMIN_AUTH_NONE_ANY_ADDRESS is set.
//
// Require authenticates every admin route; RequireAdmin, layered inside it,
// guards mutations.
package auth
