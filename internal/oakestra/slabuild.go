package oakestra

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// MaxNameLen is the longest application, namespace or microservice name
// the SLA schema accepts (^[a-zA-Z0-9]{1,32}$).
const MaxNameLen = 32

// ValidName reports whether s matches the SLA name pattern.
func ValidName(s string) bool {
	if s == "" || len(s) > MaxNameLen {
		return false
	}
	for _, r := range s {
		if !isAlnum(r) {
			return false
		}
	}
	return true
}

func isAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// HashedName builds a valid, stable microservice name from a readable
// prefix and a key: the prefix with every non-alphanumeric rune dropped,
// followed by the first hashLen hex digits of sha256(key). The prefix is
// shortened when needed so the result never exceeds MaxNameLen, and hashLen
// is clamped to [4, MaxNameLen-1].
func HashedName(prefix, key string, hashLen int) string {
	hashLen = min(max(hashLen, 4), MaxNameLen-1)
	var b strings.Builder
	for _, r := range prefix {
		if isAlnum(r) {
			b.WriteRune(r)
		}
	}
	p := b.String()
	if len(p) > MaxNameLen-hashLen {
		p = p[:MaxNameLen-hashLen]
	}
	sum := sha256.Sum256([]byte(key))
	return p + hex.EncodeToString(sum[:])[:hashLen]
}

// ApplicationName and ApplicationNamespace name the one Oakestra
// application that owns every job service of this addon. They are the
// defaults of OAS_APP_NAME and OAS_APP_NS.
const (
	ApplicationName      = "oakassistant"
	ApplicationNamespace = "oas"
)

// JobSpec is everything decided about one job container.
type JobSpec struct {
	// Name and Namespace must match ^[a-zA-Z0-9]{1,32}$. Derive Name from
	// the job id with HashedName, so a server that crashed between creating
	// the service and recording its id finds it again by name.
	Name, Namespace string
	// Image is the container image.
	Image string
	// Command is the complete argv, executable first, rendered as SLA
	// "cmd", which replaces the image's ENTRYPOINT and CMD together. The
	// node engine never reads SLA "args", so there is no separate args
	// field. Empty keeps the image's own entrypoint and command.
	Command []string
	// Env becomes the SLA environment as "KEY=VALUE" entries, sorted by
	// key so the same spec always renders the same SLA.
	Env map[string]string
	// MemoryMB must be positive. The scheduler only compares it with a
	// node's available memory; nothing enforces it at runtime.
	MemoryMB int
	// VCPUs is the number of CPUs to ask for; 0 leaves it out.
	VCPUs int
	// Cluster and Node are candidate names for a direct placement
	// constraint. Both empty lets Oakestra place the job; Cluster alone
	// pins the cluster; Node needs Cluster.
	Cluster, Node string
}

// BuildJobService validates spec and renders the SLA microservice of a job:
// a one_shot container, so exit code 0 ends as COMPLETED instead of DEAD.
// Every problem is reported at once.
func BuildJobService(spec JobSpec) (Microservice, error) {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !ValidName(spec.Name) {
		bad("name %q must match ^[a-zA-Z0-9]{1,32}$", spec.Name)
	}
	if !ValidName(spec.Namespace) {
		bad("namespace %q must match ^[a-zA-Z0-9]{1,32}$", spec.Namespace)
	}
	if strings.TrimSpace(spec.Image) == "" {
		bad("image is empty")
	}
	if len(spec.Command) > 0 && spec.Command[0] == "" {
		bad("command must start with the executable")
	}
	if spec.MemoryMB <= 0 {
		bad("memory must be positive")
	}
	if spec.VCPUs < 0 {
		bad("vcpus must not be negative")
	}
	if spec.Node != "" && spec.Cluster == "" {
		bad("node %q needs a cluster for the direct constraint", spec.Node)
	}
	for k := range spec.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			bad("environment key %q is not a valid variable name", k)
		}
	}
	if len(errs) > 0 {
		return Microservice{}, fmt.Errorf("oakestra: job service %s: %w", spec.Name, errors.Join(errs...))
	}

	ms := Microservice{
		MicroserviceName:      spec.Name,
		MicroserviceNamespace: spec.Namespace,
		Virtualization:        VirtualizationContainer,
		Code:                  QualifyImage(spec.Image),
		Memory:                spec.MemoryMB,
		VCPUs:                 spec.VCPUs,
		OneShot:               true,
		Cmd:                   slices.Clone(spec.Command),
	}
	for _, k := range slices.Sorted(maps.Keys(spec.Env)) {
		ms.Environment = append(ms.Environment, k+"="+spec.Env[k])
	}
	if spec.Cluster != "" {
		ms.Constraints = []Constraint{{Type: ConstraintDirect, Cluster: spec.Cluster, Node: spec.Node}}
	}
	return ms, nil
}

// QualifyImage applies Docker's reference normalization: a reference whose
// first path component is not a registry host gets "docker.io/", and a
// single-component Docker Hub name gets "library/". The node engine hands
// SLA "code" to containerd unchanged, and containerd does not normalize, so
// "org/runner" would be read as repository "runner" on a registry named
// "org" and fail with a DNS error. Already qualified references are
// returned as they are.
func QualifyImage(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ref
	}
	first, rest, hasSlash := strings.Cut(ref, "/")
	if hasSlash && (strings.ContainsAny(first, ".:") || first == "localhost") {
		if first == "docker.io" && !strings.Contains(rest, "/") {
			return "docker.io/library/" + rest
		}
		return ref
	}
	if !hasSlash {
		return "docker.io/library/" + ref
	}
	return "docker.io/" + ref
}

// NewApplication returns an application with no services; they are added
// one by one through CreateService.
func NewApplication(name, namespace, desc string) (Application, error) {
	if !ValidName(name) || !ValidName(namespace) {
		return Application{}, fmt.Errorf("oakestra: application %q.%q: names must match ^[a-zA-Z0-9]{1,32}$", name, namespace)
	}
	return Application{
		ApplicationName:      name,
		ApplicationNamespace: namespace,
		ApplicationDesc:      desc,
		Microservices:        []Microservice{},
	}, nil
}

// ApplicationSLA wraps an application into the SLA document POST
// /api/application/ expects.
func ApplicationSLA(customerID string, app Application) SLA {
	if app.Microservices == nil {
		app.Microservices = []Microservice{}
	}
	return SLA{SLAVersion: SLAVersion, CustomerID: customerID, Applications: []Application{app}}
}

// ServiceSLA wraps one microservice into the SLA document POST
// /api/service/ expects: the existing application's id, name and namespace
// (the schema requires all three) and the single new microservice.
func ServiceSLA(customerID string, app ApplicationInfo, ms Microservice) SLA {
	ms.MicroserviceID = ""
	return SLA{
		SLAVersion: SLAVersion,
		CustomerID: customerID,
		Applications: []Application{{
			ApplicationID:        app.ApplicationID,
			ApplicationName:      app.ApplicationName,
			ApplicationNamespace: app.ApplicationNamespace,
			ApplicationDesc:      app.ApplicationDesc,
			Microservices:        []Microservice{ms},
		}},
	}
}
