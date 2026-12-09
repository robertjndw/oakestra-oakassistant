package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("oas-fakeoak failed", "err", err)
		os.Exit(1)
	}
}

// envPrefix turns flag -node-ip into OAS_FAKEOAK_NODE_IP.
const envPrefix = "OAS_FAKEOAK_"

type flags struct {
	listen      string
	nodes       int
	clusters    int
	nodeMemMB   int
	nodeUsedMB  int
	vcpus       int
	arch        string
	nodeIP      string
	clusterIP   string
	user        string
	password    string
	publicURL   string
	stageDelay  time.Duration
	jobDuration time.Duration
	exec        bool
	execBinDir  string
}

// parseFlags reads args with defaults taken from the environment through
// lookup (os.LookupEnv in production), so compose can configure the fake
// without a command line.
func parseFlags(args []string, lookup func(string) (string, bool)) (flags, error) {
	var f flags
	fs := flag.NewFlagSet("oas-fakeoak", flag.ContinueOnError)
	fs.StringVar(&f.listen, "listen", ":10000", "listen address for the fake system manager and abstractors")
	fs.IntVar(&f.nodes, "nodes", 2, "number of simulated worker nodes (node1, node2, ...), spread round-robin over the clusters")
	fs.IntVar(&f.clusters, "clusters", 1, "number of clusters (cluster1, cluster2, ...)")
	fs.IntVar(&f.nodeMemMB, "node-mem-mb", 32768, "total memory per node in MiB")
	fs.IntVar(&f.nodeUsedMB, "node-used-mb", 4096, "memory in use by other software per node in MiB")
	fs.IntVar(&f.vcpus, "vcpus", 8, "CPUs per node")
	fs.StringVar(&f.arch, "arch", "amd64", "node architecture (GOARCH)")
	fs.StringVar(&f.nodeIP, "node-ip", "127.0.0.1", "IP or hostname every node reports")
	fs.StringVar(&f.clusterIP, "cluster-ip", "127.0.0.254", "IP every cluster reports; nothing listens there, use the abstractor overrides")
	fs.StringVar(&f.user, "user", "", "accept only this user (any credentials when empty)")
	fs.StringVar(&f.password, "password", "", "password for -user")
	fs.StringVar(&f.publicURL, "public-url", "", "base URL the server reaches this fake at, for the printed settings")
	fs.DurationVar(&f.stageDelay, "stage-delay", 2*time.Second,
		"how long a new instance stays NODE_SCHEDULED and then INSTANTIATION before it runs; 0 starts it at once")
	fs.DurationVar(&f.jobDuration, "job-duration", 10*time.Second,
		"how long a running instance takes to exit 0 (COMPLETED for one_shot services); 0 keeps it running until POST /__fake/services/{id}/exit")
	fs.BoolVar(&f.exec, "exec", false,
		"run each instance's cmd as a local subprocess with the service's environment and report its exit code (replaces -job-duration)")
	fs.StringVar(&f.execBinDir, "exec-bin-dir", "", "with -exec, look up the cmd here before PATH (for example ./bin with a local oas-runner)")

	var envErrs []error
	fs.VisitAll(func(fl *flag.Flag) {
		key := envPrefix + strings.ToUpper(strings.ReplaceAll(fl.Name, "-", "_"))
		if v, ok := lookup(key); ok {
			if err := fs.Set(fl.Name, v); err != nil {
				envErrs = append(envErrs, fmt.Errorf("%s: %w", key, err))
			}
		}
	})
	if err := errors.Join(envErrs...); err != nil {
		return flags{}, err
	}
	if err := fs.Parse(args); err != nil {
		return flags{}, err
	}
	switch {
	case f.nodes < 0:
		return flags{}, errors.New("-nodes must not be negative")
	case f.clusters < 1:
		return flags{}, errors.New("-clusters must be at least 1")
	case f.nodeUsedMB >= f.nodeMemMB:
		return flags{}, errors.New("-node-used-mb must be below -node-mem-mb")
	case (f.user == "") != (f.password == ""):
		return flags{}, errors.New("-user and -password go together")
	case f.nodeIP == "":
		return flags{}, errors.New("-node-ip is empty")
	case f.stageDelay < 0:
		return flags{}, errors.New("-stage-delay must not be negative")
	case f.jobDuration < 0:
		return flags{}, errors.New("-job-duration must not be negative")
	}
	return f, nil
}

func run(args []string) error {
	f, err := parseFlags(args, os.LookupEnv)
	if err != nil {
		return err
	}
	logger := httpx.NewLogger(slog.LevelInfo)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	h, closeFn, err := newHandler(ctx, f, logger)
	if err != nil {
		return err
	}
	defer closeFn()
	logger.Info("starting oas-fakeoak", "listen", f.listen, "clusters", f.clusters, "nodes", f.nodes,
		"node_ip", f.nodeIP, "stage_delay", f.stageDelay, "job_duration", f.jobDuration, "exec", f.exec)
	logSettings(logger, f)
	return httpx.Serve(ctx, f.listen, h)
}

// newHandler builds the seeded fake with its admin API. Simulated job exits
// and exec-mode processes stop with ctx; the returned func removes the
// exec mode's scratch directories.
func newHandler(ctx context.Context, f flags, logger *slog.Logger) (http.Handler, func(), error) {
	opts := oakestratest.Options{Logger: logger, StageDelay: f.stageDelay}
	if f.user != "" {
		opts.Users = map[string]string{f.user: f.password}
	}
	var fake *oakestratest.Fake
	closeFn := func() {}
	switch {
	case f.exec:
		ex, err := newExecutor(ctx, logger, f.execBinDir)
		if err != nil {
			return nil, nil, err
		}
		opts.OnDeploy, opts.OnUndeploy, closeFn = ex.start, ex.stop, ex.close
		// The executor reports exits through the fake, which only exists
		// once its options are complete.
		defer func() { ex.setFake(fake) }()
	case f.jobDuration > 0:
		opts.OnDeploy = func(_ context.Context, d oakestratest.Deployment) error {
			// OnDeploy runs before the instance turns RUNNING, so the exit
			// has to happen later and off this goroutine.
			go simulateExit(ctx, fake, d, f.jobDuration, logger)
			return nil
		}
	}
	fake = oakestratest.New(opts)
	if err := seed(fake, f); err != nil {
		return nil, nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("GET /healthz", httpx.Healthz("oas-fakeoak"))
	(&admin{fake: fake, defaults: f}).routes(mux)
	mux.Handle("/", fake)
	return httpx.Chain(mux, httpx.RequestIDs, httpx.Logging(logger), httpx.Recover), closeFn, nil
}

// simulateExit ends d's instance with exit code 0 after delay, as a runner
// container that finished its job would. A service deleted in the meantime
// is not an error worth more than a debug line.
func simulateExit(ctx context.Context, fake *oakestratest.Fake, d oakestratest.Deployment, delay time.Duration, logger *slog.Logger) {
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return
	case <-t.C:
	}
	if err := fake.ExitInstance(d.ServiceID, 0); err != nil {
		logger.Debug("simulated exit skipped", "service", d.FullName, "err", err)
		return
	}
	logger.Info("simulated exit 0", "service", d.FullName)
}

func clusterName(i int) string { return fmt.Sprintf("cluster%d", i+1) }

func nodeNames(n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, fmt.Sprintf("node%d", i+1))
	}
	return out
}

func seed(fake *oakestratest.Fake, f flags) error {
	for i := range f.clusters {
		fake.AddCluster(clusterName(i), f.clusterIP)
	}
	for i, name := range nodeNames(f.nodes) {
		if _, err := fake.AddNode(clusterName(i%f.clusters), nodeSpec(f, name)); err != nil {
			return err
		}
	}
	return nil
}

func nodeSpec(f flags, name string) oakestratest.NodeSpec {
	return oakestratest.NodeSpec{
		Name:     name,
		IP:       f.nodeIP,
		Arch:     f.arch,
		MemoryMB: f.nodeMemMB,
		UsedMB:   f.nodeUsedMB,
		VCPUs:    f.vcpus,
	}
}

// baseURL is how the server reaches this fake: -public-url, or the listen
// address with a wildcard host replaced by localhost.
func baseURL(f flags) string {
	if f.publicURL != "" {
		return strings.TrimRight(f.publicURL, "/")
	}
	host, port, err := net.SplitHostPort(f.listen)
	if err != nil {
		return "http://localhost:10000"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// abstractorOverrides is the OAS_CLUSTER_ABSTRACTOR_OVERRIDES value that
// reaches every cluster's abstractor on this fake.
func abstractorOverrides(f flags) string {
	base := baseURL(f)
	pairs := make([]string, 0, f.clusters)
	for i := range f.clusters {
		pairs = append(pairs, clusterName(i)+"="+base+oakestratest.AbstractorPath(clusterName(i)))
	}
	return strings.Join(pairs, ",")
}

func logSettings(logger *slog.Logger, f flags) {
	logger.Info("server settings for this fake",
		"OAS_OAKESTRA_API", baseURL(f),
		"OAS_CLUSTER_ABSTRACTOR_OVERRIDES", abstractorOverrides(f))
}
