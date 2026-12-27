package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HarnageaGabriel/varco/internal/diag"
)

func tlsVersionServer(t *testing.T, minVersion, maxVersion uint16, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{MinVersion: minVersion, MaxVersion: maxVersion}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// Source: crypto/tls MinVersion/MaxVersion and net/http/httptest StartTLS; a
// handshake-only probe reports the versions the server accepts and sends no
// HTTP request.
func TestTLSVersionsAccepted(t *testing.T) {
	tests := []struct {
		name       string
		minVersion uint16
		maxVersion uint16
		want       []string
	}{
		{"TLS 1.2 only", tls.VersionTLS12, tls.VersionTLS12, []string{"TLS1.2"}},
		{"TLS 1.3 only", tls.VersionTLS13, tls.VersionTLS13, []string{"TLS1.3"}},
		{"TLS 1.0 to 1.3", tls.VersionTLS10, tls.VersionTLS13, []string{"TLS1.0", "TLS1.1", "TLS1.2", "TLS1.3"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var hits atomic.Int32
			server := tlsVersionServer(t, test.minVersion, test.maxVersion, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				hits.Add(1)
			}))
			got, err := TLSVersions(context.Background(), TLSVersionsRequest{
				Endpoint: endpointOf(t, server.Listener.Addr().String()),
				SNI:      "api.example.com",
				Timeout:  5 * time.Second,
			})
			if err != nil {
				t.Fatalf("TLSVersions: %v", err)
			}
			if strings.Join(got.Accepted, ",") != strings.Join(test.want, ",") {
				t.Fatalf("accepted = %v, want %v", got.Accepted, test.want)
			}
			if got.Refusal != "" {
				t.Fatalf("refusal = %q, want empty", got.Refusal)
			}
			if hits.Load() != 0 {
				t.Fatalf("server received %d HTTP requests, want 0", hits.Load())
			}
		})
	}
}

// Source: docs/limitations.md TLS sections; a plain HTTP port fails every TLS
// handshake and the refusal is a short classified reason, not raw remote text.
func TestTLSVersionsPlainHTTPPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(server.Close)
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, server.Listener.Addr().String()),
		SNI:      "api.example.com",
		Timeout:  5 * time.Second,
	})
	if err == nil {
		t.Fatal("TLSVersions against a plain HTTP port succeeded")
	}
	if len(got.Accepted) != 0 {
		t.Fatalf("accepted = %v, want none", got.Accepted)
	}
	if got.Refusal == "" || strings.ContainsAny(got.Refusal, "\r\n") || len(got.Refusal) > 64 {
		t.Fatalf("refusal = %q, want a short classified reason", got.Refusal)
	}
}

// Source: docs/adr/0013-one-sided-probe-failure.md; a peer that closes the
// connection during the handshake is a refusal, not accepted.
func TestTLSVersionsDroppedConnection(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, listener.Addr().String()),
		SNI:      "api.example.com",
		Timeout:  5 * time.Second,
	})
	if err == nil {
		t.Fatal("TLSVersions against a dropped connection succeeded")
	}
	if len(got.Accepted) != 0 {
		t.Fatalf("accepted = %v, want none", got.Accepted)
	}
	if got.Refusal == "" {
		t.Fatal("dropped connection has no refusal reason")
	}
}

func TestTLSVersionsSNIAndPacing(t *testing.T) {
	var mu sync.Mutex
	var sni string
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		mu.Lock()
		sni = hello.ServerName
		mu.Unlock()
		return nil, nil
	}}
	server.StartTLS()
	t.Cleanup(server.Close)
	attempts := 0
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, server.Listener.Addr().String()),
		SNI:      "sni.example.com",
		Timeout:  5 * time.Second,
		BeforeHandshake: func(context.Context) error {
			attempts++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Accepted) == 0 {
		t.Fatal("no version accepted")
	}
	if attempts != 4 {
		t.Fatalf("BeforeHandshake calls = %d, want 4", attempts)
	}
	mu.Lock()
	defer mu.Unlock()
	if sni != "sni.example.com" {
		t.Fatalf("SNI = %q, want sni.example.com", sni)
	}
}

func TestTLSVersionsInvalidSNI(t *testing.T) {
	_, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, "127.0.0.1:1"),
		SNI:      "bad sni",
		Timeout:  time.Second,
	})
	var diagnostic *diag.Error
	if !errors.As(err, &diagnostic) || diagnostic.Diagnostic.Code != diag.CodeInvalidFlag {
		t.Fatalf("err = %v, want VAR-CFG-0001", err)
	}
}
