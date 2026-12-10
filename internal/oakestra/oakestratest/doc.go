// Package oakestratest is an in-memory fake of the Oakestra APIs the addon
// uses: the system manager's auth, cluster, application, service and
// instance endpoints, and one resource abstractor per cluster. It is an
// http.Handler, so tests serve it with httptest and cmd/oas-fakeoak serves
// it on a real port.
//
// Behaviour follows the real components closely enough to exercise the
// client (JWT-shaped tokens with a 10 minute expiry, refresh tokens, 401 on
// expiry, 409 on duplicate applications, the 500 on deleting a missing
// service) while staying deterministic: ids are counters and deploying an
// instance places it synchronously on the node named by the direct
// constraint (or the first active node without one), with publicip set to
// that node's IP.
//
// Options.StageDelay makes a new instance walk through NODE_SCHEDULED and
// INSTANTIATION, that long each, before it runs, as a real node reports
// pulling the image; the deploy request then answers at once. Without it
// (the default) the instance runs before the request returns.
//
// Containers never end on their own. ExitInstance simulates the exit the
// node engine reports: COMPLETED for a one_shot service that exits 0, DEAD
// otherwise. SetInstanceStatus holds an instance in any status. Unlike the
// real system manager the fake never redeploys a DEAD or FAILED instance,
// so tests can observe the status; code under test must still delete the
// service, as it must against Oakestra.
//
// Like the real scheduler, placement fails when the pinned node lacks a CSI
// driver one of the service's volumes names: the service gets the status
// NoActiveClusterWithCapacity and a status_detail naming the driver, and no
// instance is created. Every node advertises HostpathCSIDriver unless
// NodeSpec.CSIDrivers says otherwise.
//
// Every cluster's abstractor is served under /cluster/{name}/api/v1/...
// (see AbstractorPath); the first cluster is also served at /api/v1/... so
// a single-cluster setup works with the default http://<cluster ip>:<port>
// URL scheme.
//
// The Go API (AddNode, UpdateNode, RemoveNode, ExitInstance, Fail,
// ExpireTokens, Services, ...) lets tests drive and inspect the fake
// directly.
package oakestratest
