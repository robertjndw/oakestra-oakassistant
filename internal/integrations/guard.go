package integrations

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"syscall"
)

// addrClass is how the guard sees an address.
type addrClass int

const (
	classPublic addrClass = iota
	// classPrivate: loopback, private, shared (CGNAT), unique local,
	// documentation and other reserved ranges. Allowed only with
	// allow_private_network.
	classPrivate
	// classForbidden: link-local, cloud metadata, unspecified, multicast
	// and broadcast. Never allowed: nothing an admin means to reach lives
	// there, and metadata services hand out cloud credentials.
	classForbidden
)

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

var (
	forbidden4 = mustPrefixes(
		"0.0.0.0/8",          // this network; 0.0.0.0 reaches the local host on Linux
		"169.254.0.0/16",     // link-local, home of most metadata services
		"224.0.0.0/4",        // multicast
		"255.255.255.255/32", // broadcast
	)
	// metadata4 are cloud metadata addresses outside link-local.
	metadata4 = mustPrefixes(
		"100.100.100.200/32", // Alibaba Cloud
		"168.63.129.16/32",   // Azure wire server
	)
	private4 = mustPrefixes(
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", // RFC 1918
		"127.0.0.0/8",     // loopback
		"100.64.0.0/10",   // shared address space (CGNAT)
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // documentation
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"198.18.0.0/15",   // benchmarking
		"192.88.99.0/24",  // deprecated 6to4 relay anycast
		"240.0.0.0/4",     // reserved
	)
	forbidden6 = mustPrefixes(
		"::/128",    // unspecified
		"fe80::/10", // link-local
		"fec0::/10", // deprecated site-local
		"ff00::/8",  // multicast
	)
	metadata6 = mustPrefixes(
		"fd00:ec2::254/128", // AWS instance metadata over IPv6
	)
	private6 = mustPrefixes(
		"::1/128",        // loopback
		"::/96",          // deprecated IPv4-compatible addresses
		"fc00::/7",       // unique local
		"64:ff9b:1::/48", // local-use NAT64
		"100::/64",       // discard
		"2001:db8::/32",  // documentation
		"2001:2::/48",    // benchmarking
		"2001:10::/28",   // ORCHID
		"2001:20::/28",   // ORCHIDv2
		"3fff::/20",      // documentation
		"5f00::/16",      // segment routing SIDs
	)
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
	teredo    = netip.MustParsePrefix("2001::/32")
)

func inAny(a netip.Addr, ps []netip.Prefix) bool {
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// classify sorts an address. IPv6 forms that carry an IPv4 address
// (IPv4-mapped, NAT64, 6to4, Teredo) are judged by the IPv4 address they
// lead to as well, since a gateway on the way may deliver them there.
func classify(a netip.Addr) addrClass {
	a = a.WithZone("")
	if a.Is4In6() {
		return classify(a.Unmap())
	}
	if a.Is4() {
		switch {
		case inAny(a, forbidden4), inAny(a, metadata4):
			return classForbidden
		case inAny(a, private4):
			return classPrivate
		default:
			return classPublic
		}
	}
	switch {
	case !a.IsValid():
		return classForbidden
	case inAny(a, forbidden6), inAny(a, metadata6):
		return classForbidden
	case inAny(a, private6):
		return classPrivate
	}
	b := a.As16()
	var embedded netip.Addr
	switch {
	case nat64.Contains(a):
		embedded = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	case sixToFour.Contains(a):
		embedded = netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})
	case teredo.Contains(a):
		// The client's address is stored inverted in the last 32 bits.
		embedded = netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]})
	default:
		return classPublic
	}
	return classify(embedded)
}

// allowed reports whether a connection to a may be made.
func allowed(a netip.Addr, allowPrivate bool) bool {
	switch classify(a) {
	case classPublic:
		return true
	case classPrivate:
		return allowPrivate
	case classForbidden:
		return false
	default:
		return false
	}
}

// refusedError is the guard refusing every address a host resolved to.
type refusedError struct{ allowPrivate bool }

func (e *refusedError) Error() string {
	if e.allowPrivate {
		return "integrations: address refused (link-local, metadata or other forbidden range)"
	}
	return "integrations: address refused (private, loopback or reserved range)"
}

// resolveError is a failed name lookup. It keeps no detail: the lookup's
// own error names the host, which for a chat kind is not secret but is not
// needed either.
type resolveError struct{}

func (resolveError) Error() string { return "integrations: name lookup failed" }

// policyKey carries the integration's allow_private_network to the dialer
// through the request's context, so one transport serves every
// integration and nothing can reach the dialer without a policy: a missing
// value means the strict one.
type policyKey struct{}

func withPolicy(ctx context.Context, allowPrivate bool) context.Context {
	return context.WithValue(ctx, policyKey{}, allowPrivate)
}

func allowPrivateFrom(ctx context.Context) bool {
	v, _ := ctx.Value(policyKey{}).(bool)
	return v
}

// ResolveFunc looks up the addresses of a host name.
type ResolveFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// DialFunc connects to an address that is always an IP literal and port,
// already approved by the guard.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// dialGuarded resolves address itself and dials only approved IP literals,
// so the address checked is the address connected to and a second lookup
// (DNS rebinding) never happens.
func (c *Client) dialGuarded(ctx context.Context, network, address string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	portNum, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, err
	}
	allowPrivate := allowPrivateFrom(ctx)
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{ip}
	} else {
		addrs, err = c.resolve(ctx, host)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, resolveError{}
		}
		if len(addrs) == 0 {
			return nil, resolveError{}
		}
	}
	var dialErr error
	for _, a := range addrs {
		a = a.WithZone("")
		if !allowed(a, allowPrivate) {
			continue
		}
		conn, err := c.dial(ctx, network, netip.AddrPortFrom(a.Unmap(), uint16(portNum)).String())
		if err == nil {
			return conn, nil
		}
		dialErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if dialErr != nil {
		return nil, dialErr
	}
	return nil, &refusedError{allowPrivate: allowPrivate}
}

func defaultResolve(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// defaultDialer checks the socket's address once more right before the
// connect, in case anything between dialGuarded and the kernel changed it.
func defaultDialer() DialFunc {
	d := &net.Dialer{
		Timeout: dialTimeout,
		ControlContext: func(ctx context.Context, _, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !allowed(ap.Addr(), allowPrivateFrom(ctx)) {
				return &refusedError{allowPrivate: allowPrivateFrom(ctx)}
			}
			return nil
		},
	}
	return d.DialContext
}

func isRefused(err error) bool {
	var r *refusedError
	return errors.As(err, &r)
}
