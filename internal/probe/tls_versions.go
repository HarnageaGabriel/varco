package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/endpoint"
	"github.com/HarnageaGabriel/varco/internal/result"
)

// TLS protocol versions probed in ascending order. Weak protocol versions are
// offered only to learn what the server accepts; no application data is sent.
var tlsProtocolVersions = []struct {
	version uint16
	name    string
}{
	{tls.VersionTLS10, "TLS1.0"},
	{tls.VersionTLS11, "TLS1.1"},
	{tls.VersionTLS12, "TLS1.2"},
	{tls.VersionTLS13, "TLS1.3"},
}

// TLSVersionsRequest configures one handshake-only TLS protocol version probe.
type TLSVersionsRequest struct {
	Endpoint endpoint.Endpoint
	SNI      string
	Timeout  time.Duration
	// BeforeHandshake, when set, is called before each version handshake so
	// the caller can pace every handshake through its shared rate limiter.
	BeforeHandshake func(context.Context) error
}

// TLSVersions opens one connection per TLS protocol version (1.0, 1.1, 1.2 and
// 1.3) and records which versions the endpoint accepted, without sending any
// HTTP request. SNI handling, InsecureSkipVerify and the dial timeout match Do.
// When no version is accepted the result carries only a short classified
// refusal reason and the returned error wraps the last failed handshake.
func TLSVersions(ctx context.Context, request TLSVersionsRequest) (result.TLSVersions, error) {
	if !ValidWireSNI(request.SNI) {
		return result.TLSVersions{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid TLS SNI server name (length %d)", len(request.SNI)), nil)
	}
	if request.Timeout <= 0 {
		request.Timeout = defaultTimeout
	}
	accepted := make([]string, 0, len(tlsProtocolVersions))
	var firstErr error
	for _, candidate := range tlsProtocolVersions {
		if request.BeforeHandshake != nil {
			if err := request.BeforeHandshake(ctx); err != nil {
				return result.TLSVersions{}, err
			}
		}
		err := handshakeTLSVersion(ctx, request.Endpoint, request.SNI, candidate.version, request.Timeout)
		if err == nil {
			accepted = append(accepted, candidate.name)
			continue
		}
		if ctx.Err() != nil {
			return result.TLSVersions{}, ctx.Err()
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if len(accepted) == 0 {
		return result.TLSVersions{Accepted: accepted, Refusal: classifyTLSRefusal(firstErr)}, firstErr
	}
	return result.TLSVersions{Accepted: accepted}, nil
}

func handshakeTLSVersion(ctx context.Context, target endpoint.Endpoint, sni string, version uint16, timeout time.Duration) error {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(attemptCtx, "tcp", target.String())
	if err != nil {
		return ioFailure(attemptCtx, target.String(), "", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(attemptCtx, func() {
		if errors.Is(attemptCtx.Err(), context.Canceled) {
			_ = conn.Close()
		}
	})
	defer stop()
	if deadline, ok := attemptCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // probes learn which protocols are accepted; they do not assert trust.
		MinVersion:         version,
		MaxVersion:         version,
		ServerName:         sni,
		NextProtos:         []string{"http/1.1"},
	}
	tlsConn := tls.Client(conn, tlsConfig)
	if err := tlsConn.HandshakeContext(attemptCtx); err != nil {
		return ioFailure(attemptCtx, target.String(), "tls handshake", err)
	}
	return nil
}

// classifyTLSRefusal reduces a failed handshake to a short reason; raw error
// text from the peer never reaches the result.
func classifyTLSRefusal(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var recordHeader tls.RecordHeaderError
	var alert tls.AlertError
	var verification *tls.CertificateVerificationError
	if errors.As(err, &recordHeader) || errors.As(err, &alert) || errors.As(err, &verification) {
		return "TLS handshake failure"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "connection closed"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "timeout"
		}
		return "connection failed"
	}
	return "connection closed"
}
