package engine

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/endpoint"
	"github.com/HarnageaGabriel/varco/internal/model"
	"github.com/HarnageaGabriel/varco/internal/policy"
	"github.com/HarnageaGabriel/varco/internal/probe"
	"github.com/HarnageaGabriel/varco/internal/result"
)

// TLS version probes are keyed by the SNI actually sent; an empty SNI does not
// fall back to the Host header, so (Host=a, SNI="") and (Host=b, SNI=a) are
// two distinct probes.
func TestRunTLSVersionsKeyUsesWireSNI(t *testing.T) {
	cases := []model.ProbeCase{
		httpsCase("a", "a.example.com", "", "/a"),
		httpsCase("b", "b.example.com", "a.example.com", "/b"),
	}
	var mu sync.Mutex
	calls := map[string]int{}
	config := RunConfig{
		Cases:       cases,
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 1,
		Now:         runNow,
		TLSVersions: func(ctx context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
			mu.Lock()
			calls[request.Endpoint.String()+"|"+request.SNI]++
			mu.Unlock()
			for range 4 {
				if request.BeforeHandshake != nil {
					if err := request.BeforeHandshake(ctx); err != nil {
						return result.TLSVersions{}, err
					}
				}
			}
			return result.TLSVersions{Accepted: []string{"TLS1.2", "TLS1.3"}}, nil
		},
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, okProbe)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeEquivalent {
		t.Fatalf("verdict = %s, want EQUIVALENT", report.Verdict)
	}
	want := map[string]int{
		"10.0.0.1:443|":              1,
		"10.0.0.1:443|a.example.com": 1,
		"10.0.0.2:443|":              1,
		"10.0.0.2:443|a.example.com": 1,
	}
	for key, count := range want {
		if calls[key] != count {
			t.Fatalf("TLS version probes = %v, want %v", calls, want)
		}
	}
	if len(calls) != len(want) {
		t.Fatalf("TLS version probes = %v, want %v", calls, want)
	}
}

func httpsCase(id, host, sni, path string) model.ProbeCase {
	return model.ProbeCase{ID: id, Host: host, SNI: sni, Scheme: "https", Method: "GET", Path: path, Family: "base"}
}

func okProbe(context.Context, probe.Request) (result.Result, error) {
	return result.Result{StatusCode: 200}, nil
}

// Source: issue #15; each https endpoint is probed for its accepted TLS
// protocol versions once per run, not once per case or repeat, and every
// handshake passes the rate limiter.
func TestRunTLSVersionsProbedOncePerEndpoint(t *testing.T) {
	cases := []model.ProbeCase{
		httpsCase("a", "api.example.com", "api.example.com", "/a"),
		httpsCase("b", "api.example.com", "api.example.com", "/b"),
		httpsCase("c", "api.example.com", "api.example.com", "/c"),
		httpsCase("d", "api.example.com", "api.example.com", "/d"),
	}
	var mu sync.Mutex
	calls := map[string]int{}
	config := RunConfig{
		Cases:       cases,
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 4,
		Now:         runNow,
		TLSVersions: func(ctx context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
			mu.Lock()
			calls[request.Endpoint.Addr.String()]++
			mu.Unlock()
			for range 4 {
				if request.BeforeHandshake != nil {
					if err := request.BeforeHandshake(ctx); err != nil {
						return result.TLSVersions{}, err
					}
				}
			}
			return result.TLSVersions{Accepted: []string{"TLS1.2", "TLS1.3"}}, nil
		},
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(128)}, okProbe)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeEquivalent {
		t.Fatalf("verdict = %s, want EQUIVALENT", report.Verdict)
	}
	if calls["10.0.0.1"] != 1 || calls["10.0.0.2"] != 1 {
		t.Fatalf("TLS version probes = %v, want one per endpoint", calls)
	}
}

// Source: issue #15 and docs/run.md --max-requests; each TLS handshake counts
// as one request against the budget, so a case that cannot afford the probes
// is skipped as budget rather than run without the check.
func TestRunTLSVersionsBudget(t *testing.T) {
	httpCalls := 0
	tlsCalls := 0
	tlsFn := func(ctx context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
		tlsCalls++
		for range 4 {
			if request.BeforeHandshake != nil {
				if err := request.BeforeHandshake(ctx); err != nil {
					return result.TLSVersions{}, err
				}
			}
		}
		return result.TLSVersions{Accepted: []string{"TLS1.2"}}, nil
	}
	probeFn := func(context.Context, probe.Request) (result.Result, error) {
		httpCalls++
		return result.Result{StatusCode: 200}, nil
	}
	config := RunConfig{
		Cases:       []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/a")},
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 1,
		MaxRequests: 9,
		Now:         runNow,
		TLSVersions: tlsFn,
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, probeFn)
	if err != nil {
		t.Fatal(err)
	}
	if report.Coverage.Skipped != 1 || report.Cases[0].Error != "budget" {
		t.Fatalf("report = %+v", report.Cases[0])
	}
	if httpCalls != 0 || tlsCalls != 0 {
		t.Fatalf("probes ran with max-requests 9: http=%d tls=%d", httpCalls, tlsCalls)
	}

	config.MaxRequests = 10
	httpCalls, tlsCalls = 0, 0
	report, err = Run(context.Background(), config, fakeClock{ticksOf(64)}, probeFn)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeEquivalent || httpCalls != 2 || tlsCalls != 2 {
		t.Fatalf("verdict=%s http=%d tls=%d report=%+v", report.Verdict, httpCalls, tlsCalls, report.Coverage)
	}
}

// Source: docs/adr/0003-probe-safety.md and issue #15; a live TLS endpoint's
// accepted protocol versions are compared with VAR-CMP-0009.
func TestRunTLSVersionsDifference(t *testing.T) {
	server := func(minVersion, maxVersion uint16) *httptest.Server {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}))
		server.TLS = &tls.Config{MinVersion: minVersion, MaxVersion: maxVersion}
		server.StartTLS()
		t.Cleanup(server.Close)
		return server
	}
	oldServer := server(tls.VersionTLS12, tls.VersionTLS12)
	newServer := server(tls.VersionTLS13, tls.VersionTLS13)
	config := RunConfig{
		Cases:       []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/")},
		Old:         Endpoints{HTTPS: mustEndpoint(t, oldServer.Listener.Addr().String(), 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, newServer.Listener.Addr().String(), 443)},
		Timeout:     5 * time.Second,
		Rate:        10000,
		Concurrency: 1,
		Now:         runNow,
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, probe.Do)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeDifferent {
		t.Fatalf("verdict = %s, want DIFFERENT", report.Verdict)
	}
	found := false
	for _, difference := range report.Cases[0].Differences {
		if difference.Field != "tls.versions-accepted" {
			continue
		}
		found = true
		if difference.Code != diag.CodeCompareTLSVersions || difference.Old != "TLS1.2" || difference.New != "TLS1.3" {
			t.Fatalf("difference = %+v", difference)
		}
	}
	if !found {
		t.Fatalf("no tls.versions-accepted difference: %+v", report.Cases[0].Differences)
	}
}

// Source: docs/run.md match.field; an exception matches the new field exactly.
func TestRunTLSVersionsAcceptedByException(t *testing.T) {
	file, err := policy.Load([]byte("version: 1\nexceptions:\n  - id: drop-tls13\n    reason: \"the new listener is 1.2 only\"\n    match:\n      field: tls.versions-accepted\n"))
	if err != nil {
		t.Fatal(err)
	}
	config := RunConfig{
		Cases:       []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/")},
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 1,
		Now:         runNow,
		Exceptions:  file,
		TLSVersions: func(_ context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
			if request.Endpoint.Addr.String() == "10.0.0.1" {
				return result.TLSVersions{Accepted: []string{"TLS1.2", "TLS1.3"}}, nil
			}
			return result.TLSVersions{Accepted: []string{"TLS1.2"}}, nil
		},
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, okProbe)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeEquivalent {
		t.Fatalf("verdict = %s, want EQUIVALENT", report.Verdict)
	}
	difference := report.Cases[0].Differences[0]
	if !difference.Accepted || difference.ExceptionID != "drop-tls13" || difference.Field != "tls.versions-accepted" {
		t.Fatalf("difference = %+v", difference)
	}
}

// Source: docs/adr/0013-one-sided-probe-failure.md; a one-sided timeout in the
// version probe takes the one-sided failure path (VAR-CMP-0008), not a
// tls.versions-accepted set difference.
func TestRunTLSVersionsOneSidedFailure(t *testing.T) {
	config := RunConfig{
		Cases:       []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/")},
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 1,
		Now:         runNow,
		TLSVersions: func(_ context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
			if request.Endpoint.Addr.String() == "10.0.0.2" {
				return result.TLSVersions{}, context.DeadlineExceeded
			}
			return result.TLSVersions{Accepted: []string{"TLS1.2"}}, nil
		},
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, okProbe)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeDifferent {
		t.Fatalf("verdict = %s, want DIFFERENT", report.Verdict)
	}
	difference := report.Cases[0].Differences[0]
	if difference.Code != diag.CodeCompareProbe || difference.Field != "probe.timeout" {
		t.Fatalf("difference = %+v", difference)
	}
	for _, difference := range report.Cases[0].Differences {
		if difference.Field == "tls.versions-accepted" {
			t.Fatalf("unexpected set difference: %+v", difference)
		}
	}
}

// Source: docs/adr/0013-one-sided-probe-failure.md; a one-sided connection
// close during the version probe stays INCONCLUSIVE with VAR-NET-0001, not a
// set difference.
func TestRunTLSVersionsInconclusiveError(t *testing.T) {
	config := RunConfig{
		Cases:       []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/")},
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 1,
		Now:         runNow,
		TLSVersions: func(_ context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
			if request.Endpoint.Addr.String() == "10.0.0.2" {
				return result.TLSVersions{}, io.EOF
			}
			return result.TLSVersions{Accepted: []string{"TLS1.2"}}, nil
		},
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, okProbe)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeInconclusive {
		t.Fatalf("verdict = %s, want INCONCLUSIVE", report.Verdict)
	}
	if len(report.Cases[0].Differences) != 0 || !strings.Contains(report.Cases[0].Error, string(diag.CodeEndpointUnreachable)) {
		t.Fatalf("case = %+v", report.Cases[0])
	}
}

// Source: docs/limitations.md TLS section; a fully refused endpoint is a valid
// empty accepted set that compares as a set under VAR-CMP-0009.
func TestRunTLSVersionsFullyRefusedSetDifference(t *testing.T) {
	config := RunConfig{
		Cases:       []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/")},
		Old:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:         Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
		Rate:        10000,
		Concurrency: 1,
		Now:         runNow,
		TLSVersions: func(_ context.Context, request probe.TLSVersionsRequest) (result.TLSVersions, error) {
			if request.Endpoint.Addr.String() == "10.0.0.2" {
				return result.TLSVersions{Accepted: []string{}, Refusal: "TLS handshake failure"}, nil
			}
			return result.TLSVersions{Accepted: []string{"TLS1.2"}}, nil
		},
	}
	report, err := Run(context.Background(), config, fakeClock{ticksOf(64)}, okProbe)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != model.OutcomeDifferent {
		t.Fatalf("verdict = %s, want DIFFERENT", report.Verdict)
	}
	difference := report.Cases[0].Differences[0]
	if difference.Code != diag.CodeCompareTLSVersions || difference.Field != "tls.versions-accepted" || difference.Old != "TLS1.2" || difference.New != "(none)" {
		t.Fatalf("difference = %+v", difference)
	}
}

// Source: docs/run.md --dry-run; https TLS handshakes are accounted in the
// listing and its budget, and no connection is opened.
func TestDryRunTLSVersionHandshakes(t *testing.T) {
	config := RunConfig{
		Cases: []model.ProbeCase{httpsCase("a", "api.example.com", "api.example.com", "/")},
		Old:   Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New:   Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
	}
	requests := DryRun(config)
	if len(requests) != 10 {
		t.Fatalf("requests = %d, want 10 (2 HTTP + 8 TLS handshakes)", len(requests))
	}
	if got := requests[2].Line(); got != "old https 10.0.0.1:443 TLS1.0 api.example.com api.example.com -" {
		t.Fatalf("first handshake = %q", got)
	}
	if got := requests[6].Line(); got != "new https 10.0.0.2:443 TLS1.0 api.example.com api.example.com -" {
		t.Fatalf("new handshake = %q", got)
	}
	config.MaxRequests = 9
	if requests = DryRun(config); len(requests) != 0 {
		t.Fatalf("requests with max-requests 9 = %d, want 0", len(requests))
	}
}

// Source: docs/run.md Dry run; an empty SNI is its own key, so (Host=a, SNI="")
// and (Host=b, SNI=a) both list their TLS version handshakes.
func TestDryRunTLSVersionEmptySNIKey(t *testing.T) {
	config := RunConfig{
		Cases: []model.ProbeCase{
			httpsCase("a", "a.example.com", "", "/a"),
			httpsCase("b", "b.example.com", "a.example.com", "/b"),
		},
		Old: Endpoints{HTTPS: mustEndpoint(t, "10.0.0.1", 443)},
		New: Endpoints{HTTPS: mustEndpoint(t, "10.0.0.2", 443)},
	}
	requests := DryRun(config)
	if len(requests) != 20 {
		t.Fatalf("requests = %d, want 20 (4 HTTP + 16 TLS handshakes)", len(requests))
	}
	lines := make(map[string]bool)
	for _, request := range requests {
		lines[request.Line()] = true
	}
	for _, want := range []string{
		"old https 10.0.0.1:443 TLS1.0 a.example.com - -",
		"old https 10.0.0.1:443 TLS1.0 b.example.com a.example.com -",
		"new https 10.0.0.2:443 TLS1.3 a.example.com - -",
		"new https 10.0.0.2:443 TLS1.3 b.example.com a.example.com -",
	} {
		if !lines[want] {
			t.Fatalf("dry run is missing %q", want)
		}
	}
}

func TestTLSVersionKeyFollowsTheServerNameOnTheWire(t *testing.T) {
	target, err := endpoint.Parse("192.0.2.1", 443)
	if err != nil {
		t.Fatal(err)
	}
	same := [][2]string{{"", "127.0.0.1"}, {"api.example.com.", "api.example.com"}, {"", "2001:db8::1"}}
	for _, pair := range same {
		first := tlsVersionKeyFor(target, model.ProbeCase{SNI: pair[0]})
		second := tlsVersionKeyFor(target, model.ProbeCase{SNI: pair[1]})
		if first != second {
			t.Errorf("SNI %q and %q should share a key: %#v %#v", pair[0], pair[1], first, second)
		}
	}
	if tlsVersionKeyFor(target, model.ProbeCase{SNI: "a.example.com"}) == tlsVersionKeyFor(target, model.ProbeCase{SNI: "b.example.com"}) {
		t.Error("different server names must not share a key")
	}
}
