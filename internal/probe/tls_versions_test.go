package probe

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HarnageaGabriel/varco/internal/clock"
	"github.com/HarnageaGabriel/varco/internal/diag"
)

// readTLSRecord reads one raw TLS record from conn.
func readTLSRecord(conn net.Conn) ([]byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return nil, err
	}
	length := int(binary.BigEndian.Uint16(header[3:5]))
	record := make([]byte, 5+length)
	copy(record, header[:])
	if _, err := io.ReadFull(conn, record[5:]); err != nil {
		return nil, err
	}
	return record, nil
}

// clientHelloVersions extracts the protocol versions a raw ClientHello record
// offers from supported_versions, or its legacy_version when the extension is
// absent.
func clientHelloVersions(record []byte) []uint16 {
	if len(record) < 5+4+2+32+1+2+1 || record[0] != 0x16 || record[5] != 0x01 {
		return nil
	}
	b := record[9:]
	legacy := binary.BigEndian.Uint16(b[0:2])
	i := 2 + 32
	i += 1 + int(b[i])
	i += 2 + int(binary.BigEndian.Uint16(b[i:i+2]))
	i += 1 + int(b[i])
	if i+2 > len(b) {
		return []uint16{legacy}
	}
	end := i + 2 + int(binary.BigEndian.Uint16(b[i:i+2]))
	if end > len(b) {
		end = len(b)
	}
	i += 2
	for i+4 <= end {
		typ := binary.BigEndian.Uint16(b[i : i+2])
		length := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		i += 4
		if i+length > end {
			break
		}
		if typ == 0x002b && length >= 1 {
			data := b[i : i+length]
			n := int(data[0])
			if n%2 == 0 && 1+n <= length {
				versions := make([]uint16, 0, n/2)
				for j := 1; j+1 <= n; j += 2 {
					versions = append(versions, binary.BigEndian.Uint16(data[j:j+2]))
				}
				return versions
			}
		}
		i += length
	}
	return []uint16{legacy}
}

func offersVersion(versions []uint16, want uint16) bool {
	for _, version := range versions {
		if version == want {
			return true
		}
	}
	return false
}

// prefixConn replays the bytes already read from the ClientHello before
// reading the rest of the connection.
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// rawTLSVersionServer accepts raw connections and hands the first ClientHello
// record and its offered versions to handle.
func rawTLSVersionServer(t *testing.T, handle func(conn net.Conn, record []byte, versions []uint16)) string {
	t.Helper()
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
			go func() {
				defer func() { _ = conn.Close() }()
				record, err := readTLSRecord(conn)
				if err != nil {
					return
				}
				handle(conn, record, clientHelloVersions(record))
			}()
		}
	}()
	return listener.Addr().String()
}

// testTLSCertificate builds the self-signed certificate the raw servers use.
func testTLSCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	certificate, _ := newTLSCertificate(t, tlsCertificateSpec{
		commonName: "api.example.com",
		dnsNames:   []string{"api.example.com"},
		notBefore:  time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
		notAfter:   time.Date(2031, time.January, 1, 0, 0, 0, 0, time.UTC),
		serial:     1,
	})
	return certificate
}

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

// Source: docs/limitations.md TLS sections; a plain HTTP port is not speaking
// TLS, so the version check is inconclusive: an error with a short classified
// reason and no partial set.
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
	if len(got.Accepted) != 0 || got.Refusal != "" || got.ALPNNegotiated != "" {
		t.Fatalf("result = %+v, want no set, no refusal and no ALPN", got)
	}
	if strings.ContainsAny(err.Error(), "\r\n") || len(err.Error()) > 64 {
		t.Fatalf("err = %q, want a short classified reason", err)
	}
}

// Source: docs/limitations.md; a server that refuses an old version by closing
// the connection instead of sending an alert makes the check inconclusive.
// Some middleboxes refuse that way; this is a known limit.
func TestTLSVersionsClosedConnectionOnTLS10(t *testing.T) {
	certificate := testTLSCertificate(t)
	address := rawTLSVersionServer(t, func(conn net.Conn, record []byte, versions []uint16) {
		if offersVersion(versions, tls.VersionTLS10) {
			return
		}
		tlsConn := tls.Server(&prefixConn{Conn: conn, prefix: record}, &tls.Config{
			Certificates: []tls.Certificate{certificate},
			MinVersion:   tls.VersionTLS11,
			MaxVersion:   tls.VersionTLS13,
		})
		_ = tlsConn.HandshakeContext(context.Background())
		_ = tlsConn.Close()
	})
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, address),
		SNI:      "api.example.com",
		Timeout:  time.Second,
	})
	if err == nil {
		t.Fatal("TLSVersions against a closed TLS 1.0 connection succeeded")
	}
	if len(got.Accepted) != 0 || got.Refusal != "" {
		t.Fatalf("result = %+v, want no set and no refusal", got)
	}
	if err.Error() != "connection closed" {
		t.Fatalf("err = %q, want the classified reason", err)
	}
}

// Source: docs/limitations.md TLS sections; a server that accepts TLS 1.0 to
// 1.2 and stalls the TLS 1.3 handshake makes the whole check inconclusive, not
// a set missing TLS 1.3.
func TestTLSVersionsStalledTLS13(t *testing.T) {
	certificate := testTLSCertificate(t)
	var served atomic.Int32
	address := rawTLSVersionServer(t, func(conn net.Conn, record []byte, versions []uint16) {
		if offersVersion(versions, tls.VersionTLS13) {
			_ = conn.SetReadDeadline(clock.Real{}.Now().Add(5 * time.Second))
			_, _ = io.Copy(io.Discard, conn)
			return
		}
		served.Add(1)
		tlsConn := tls.Server(&prefixConn{Conn: conn, prefix: record}, &tls.Config{
			Certificates: []tls.Certificate{certificate},
			MinVersion:   tls.VersionTLS10,
			MaxVersion:   tls.VersionTLS12,
		})
		_ = tlsConn.HandshakeContext(context.Background())
		_ = tlsConn.Close()
	})
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, address),
		SNI:      "api.example.com",
		Timeout:  300 * time.Millisecond,
	})
	if err == nil {
		t.Fatalf("TLSVersions with a stalled TLS 1.3 succeeded: %+v", got)
	}
	if len(got.Accepted) != 0 || got.Refusal != "" {
		t.Fatalf("result = %+v, want no partial set and no refusal", got)
	}
	if err.Error() != "timeout" {
		t.Fatalf("err = %q, want timeout", err)
	}
	if served.Load() != 3 {
		t.Fatalf("tls 1.0-1.2 handshakes served = %d, want 3", served.Load())
	}
}

// Source: docs/limitations.md TLS sections; a server with MinVersion TLS 1.2
// refuses TLS 1.0 and 1.1 with an alert and accepts TLS 1.2 and 1.3 cleanly.
func TestTLSVersionsRefusalAlertsCleanSet(t *testing.T) {
	server := tlsVersionServer(t, tls.VersionTLS12, 0, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, server.Listener.Addr().String()),
		SNI:      "api.example.com",
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("TLSVersions: %v", err)
	}
	if strings.Join(got.Accepted, ",") != "TLS1.2,TLS1.3" || got.Refusal != "" {
		t.Fatalf("result = %+v, want TLS1.2 and TLS1.3 accepted", got)
	}
}

// Source: docs/limitations.md TLS sections; an endpoint that refuses all four
// versions with refusal alerts is a valid empty set plus a short refusal
// reason, not an error.
func TestTLSVersionsAllVersionsRefusedByAlert(t *testing.T) {
	certificate := testTLSCertificate(t)
	alert := []byte{0x15, 0x03, 0x03, 0x00, 0x02, 0x02, byte(tlsAlertProtocolVersion)}
	var attempts atomic.Int32
	address := rawTLSVersionServer(t, func(conn net.Conn, record []byte, versions []uint16) {
		if len(versions) > 1 {
			tlsConn := tls.Server(&prefixConn{Conn: conn, prefix: record}, &tls.Config{
				Certificates: []tls.Certificate{certificate},
				MinVersion:   tls.VersionTLS12,
				MaxVersion:   tls.VersionTLS13,
			})
			_ = tlsConn.HandshakeContext(context.Background())
			_ = tlsConn.Close()
			return
		}
		attempts.Add(1)
		_, _ = conn.Write(alert)
	})
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, address),
		SNI:      "api.example.com",
		Timeout:  time.Second,
	})
	if err != nil {
		t.Fatalf("TLSVersions: %v", err)
	}
	if got.Accepted == nil || len(got.Accepted) != 0 || got.Refusal == "" {
		t.Fatalf("result = %+v, want an empty accepted set and a refusal reason", got)
	}
	if got.ALPNNegotiated != "none" {
		t.Fatalf("ALPN = %q, want none", got.ALPNNegotiated)
	}
	if attempts.Load() != 4 {
		t.Fatalf("handshakes = %d, want 4", attempts.Load())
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
	if attempts != 5 {
		t.Fatalf("BeforeHandshake calls = %d, want 5", attempts)
	}
	mu.Lock()
	defer mu.Unlock()
	if sni != "sni.example.com" {
		t.Fatalf("SNI = %q, want sni.example.com", sni)
	}
}

// Source: issue #16; the ALPN handshake offers h2 and http/1.1 and reports the
// protocol the server negotiates, or none when the server negotiates none.
func TestTLSVersionsALPNNegotiated(t *testing.T) {
	tests := []struct {
		name   string
		enable bool
		protos []string
		want   string
	}{
		{"http/2 enabled", true, nil, "h2"},
		{"http/1.1 only", false, nil, "http/1.1"},
		{"no ALPN", false, []string{}, "none"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				hits.Add(1)
			}))
			server.EnableHTTP2 = test.enable
			server.TLS = &tls.Config{NextProtos: test.protos}
			server.StartTLS()
			t.Cleanup(server.Close)
			got, err := TLSVersions(context.Background(), TLSVersionsRequest{
				Endpoint: endpointOf(t, server.Listener.Addr().String()),
				SNI:      "api.example.com",
				Timeout:  5 * time.Second,
			})
			if err != nil {
				t.Fatalf("TLSVersions: %v", err)
			}
			if got.ALPNNegotiated != test.want {
				t.Fatalf("ALPN = %q, want %q", got.ALPNNegotiated, test.want)
			}
			if hits.Load() != 0 {
				t.Fatalf("server received %d HTTP requests, want 0", hits.Load())
			}
		})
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

// A server that stops at TLS 1.1 still completes the ALPN handshake: it starts
// at the lowest accepted version, so the accepted set is not lost.
func TestTLSVersionsALPNOnLegacyOnlyServer(t *testing.T) {
	server := tlsVersionServer(t, tls.VersionTLS10, tls.VersionTLS11, http.NotFoundHandler())
	got, err := TLSVersions(context.Background(), TLSVersionsRequest{
		Endpoint: endpointOf(t, server.Listener.Addr().String()),
		SNI:      "api.example.com",
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("TLSVersions: %v", err)
	}
	if strings.Join(got.Accepted, ",") != "TLS1.0,TLS1.1" {
		t.Fatalf("accepted = %v, want TLS1.0 and TLS1.1", got.Accepted)
	}
	if got.ALPNNegotiated != "http/1.1" {
		t.Fatalf("ALPN = %q, want http/1.1", got.ALPNNegotiated)
	}
}
