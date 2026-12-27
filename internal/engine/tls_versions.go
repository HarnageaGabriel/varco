package engine

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/HarnageaGabriel/varco/internal/endpoint"
	"github.com/HarnageaGabriel/varco/internal/model"
	"github.com/HarnageaGabriel/varco/internal/probe"
	"github.com/HarnageaGabriel/varco/internal/result"
)

// tlsVersionNames mirror the protocol versions probe.TLSVersions offers; each
// handshake counts as one request against the rate limit and the budget.
var tlsVersionNames = []string{"TLS1.0", "TLS1.1", "TLS1.2", "TLS1.3"}

// alpnHandshakeName is the dry-run method name of the extra ALPN handshake,
// which counts as one more request per (endpoint, SNI) key.
const alpnHandshakeName = "ALPN"

// TLSVersionsFunc sends one handshake-only TLS protocol version probe.
type TLSVersionsFunc func(context.Context, probe.TLSVersionsRequest) (result.TLSVersions, error)

// tlsVersionKey identifies one TLS protocol version probe: the endpoint
// address and port plus the SNI actually sent. An empty SNI stays empty,
// matching probe.Do; there is no fallback to the Host header.
type tlsVersionKey struct {
	Endpoint   string
	ServerName string
}

// tlsVersionCheck is one endpoint's TLS protocol version probe for a case.
type tlsVersionCheck struct {
	side   string
	target endpoint.Endpoint
	key    tlsVersionKey
}

// tlsVersionSNI is the server name the HTTP and version handshakes send:
// probe.Do passes the case SNI as-is, including an empty one, and so does the
// version probe and its cache key.
func tlsVersionSNI(item model.ProbeCase) string {
	return item.SNI
}

// tlsVersionKeyFor keys a check by what goes on the wire: crypto/tls sends no
// server name for an IP literal and drops one trailing dot, so the key does too.
func tlsVersionKeyFor(target endpoint.Endpoint, item model.ProbeCase) tlsVersionKey {
	name := strings.TrimSuffix(tlsVersionSNI(item), ".")
	if net.ParseIP(name) != nil {
		name = ""
	}
	return tlsVersionKey{Endpoint: target.String(), ServerName: name}
}

// pendingTLSVersionChecks returns the https endpoint checks of a case that the
// run has not probed yet, in old then new order. A nil map on the first case
// is treated as empty; callers mark returned keys as seen once they reserve
// their budget.
func pendingTLSVersionChecks(item model.ProbeCase, config RunConfig, seen map[tlsVersionKey]bool) []tlsVersionCheck {
	if item.Scheme != "https" {
		return nil
	}
	checks := make([]tlsVersionCheck, 0, 2)
	for _, side := range []struct {
		label     string
		endpoints Endpoints
	}{
		{model.EndpointOld, config.Old},
		{model.EndpointNew, config.New},
	} {
		target := side.endpoints.ForScheme(item.Scheme)
		key := tlsVersionKeyFor(target, item)
		if seen[key] {
			continue
		}
		duplicate := false
		for _, existing := range checks {
			if existing.key == key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			checks = append(checks, tlsVersionCheck{side: side.label, target: target, key: key})
		}
	}
	return checks
}

// tlsVersionProber probes each (endpoint, SNI) key once per run and caches the
// result for later cases. Every handshake passes the shared rate limiter via
// the probe's BeforeHandshake hook.
type tlsVersionProber struct {
	probe   TLSVersionsFunc
	cache   *tlsVersionCache
	limiter *rateLimiter
}

type tlsVersionCache struct {
	mu      sync.Mutex
	entries map[tlsVersionKey]*tlsVersionEntry
}

type tlsVersionEntry struct {
	done     chan struct{}
	versions result.TLSVersions
	err      error
}

func newTLSVersionProber(fn TLSVersionsFunc, limiter *rateLimiter) *tlsVersionProber {
	if fn == nil {
		fn = probe.TLSVersions
	}
	return &tlsVersionProber{probe: fn, cache: &tlsVersionCache{entries: make(map[tlsVersionKey]*tlsVersionEntry)}, limiter: limiter}
}

func (p *tlsVersionProber) versions(ctx context.Context, item model.ProbeCase, check tlsVersionCheck, timeout time.Duration) (result.TLSVersions, error) {
	return p.cache.get(ctx, check.key, func() (result.TLSVersions, error) {
		request := probe.TLSVersionsRequest{
			Endpoint: check.target,
			SNI:      tlsVersionSNI(item),
			Timeout:  timeout,
			BeforeHandshake: func(probeCtx context.Context) error {
				return p.limiter.wait(probeCtx)
			},
		}
		return p.probe(ctx, request)
	})
}

func (c *tlsVersionCache) get(ctx context.Context, key tlsVersionKey, probe func() (result.TLSVersions, error)) (result.TLSVersions, error) {
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		c.mu.Unlock()
		select {
		case <-entry.done:
			return entry.versions, entry.err
		case <-ctx.Done():
			return result.TLSVersions{}, ctx.Err()
		}
	}
	entry := &tlsVersionEntry{done: make(chan struct{})}
	c.entries[key] = entry
	c.mu.Unlock()
	entry.versions, entry.err = probe()
	close(entry.done)
	return entry.versions, entry.err
}
