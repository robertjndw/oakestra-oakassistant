// Command oas-fakeoak is a fake Oakestra (system manager plus one resource
// abstractor per cluster) with N simulated nodes, so the addon can be
// developed and demonstrated on a laptop. It serves
// internal/oakestra/oakestratest on one listener.
//
// Wiring the server to it: set OAS_OAKESTRA_API and
// OAS_CLUSTER_ABSTRACTOR_OVERRIDES to the values logged at start (pass
// -public-url when the server reaches the fake under another address, as in
// compose). The overrides point every cluster's abstractor at this listener
// under /cluster/<name>, for example
//
//	OAS_CLUSTER_ABSTRACTOR_OVERRIDES=cluster1=http://oas-fakeoak:10000/cluster/cluster1
//
// Clusters report -cluster-ip, 127.0.0.254 by default, which nothing
// listens on; that is why the overrides are needed.
//
// No container is started. A new instance reports NODE_SCHEDULED and then
// INSTANTIATION for -stage-delay each (2s by default) before it turns
// RUNNING. After -job-duration (10s by default) it exits 0, which ends a
// one_shot service COMPLETED and any other service DEAD, as on a real node.
// -job-duration=0 keeps instances running until the admin API ends them.
//
// -exec instead runs each instance's cmd (the SLA's cmd and args) as a
// local subprocess with the service's environment plus OAS_RUNNER_WORKDIR
// and OAS_RUNNER_SANDBOX_DIR in a scratch directory, and ends the instance
// with the process's exit code: 0 is COMPLETED for a one_shot service,
// anything else DEAD. Deleting the service kills the process. With
// -exec-bin-dir pointing at a directory holding a locally built
// oas-runner, the server's jobs run end to end without containers; the
// runner then runs without privilege separation, so the run tool is off.
//
// The simulated cluster comes from -nodes (2 by default), -clusters (1,
// nodes are spread round-robin), -node-mem-mb and -node-used-mb (total and
// used memory per node), -vcpus, -arch and -node-ip. -user and -password
// make it accept only that login, and every other credential is refused.
//
// Every flag can also be set through the environment as OAS_FAKEOAK_<FLAG>
// with dashes turned into underscores (OAS_FAKEOAK_NODE_IP); flags win.
//
// The admin API under /__fake simulates the cluster changing:
//
//	GET    /__fake/nodes                list nodes as the abstractor reports them
//	POST   /__fake/nodes                add a node; body fields name, cluster, ip,
//	                                    arch, memory_mb, used_mb, vcpus,
//	                                    csi_drivers are optional
//	PATCH  /__fake/nodes/{name}         change used_mb, memory_mb, active, csi_drivers
//	DELETE /__fake/nodes/{name}         remove a node; its instances fail
//	GET    /__fake/services             services with their instances
//	POST   /__fake/services/{id}/exit   end the latest instance; body {"code": n},
//	                                    empty means 0
package main
