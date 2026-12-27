package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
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
// 1.3) and records which versions the endpoint accepted, plus one more
// handshake offering ALPN ["h2", "http/1.1"] that records the negotiated
// protocol ("h2", "http/1.1" or "none"), without sending any HTTP request. SNI
// handling, InsecureSkipVerify and the dial timeout match Do. A version counts
// as refused only when the server answers the ClientHello with a TLS alert that
// means refusal (protocol_version, handshake_failure, insufficient_security or
// illegal_parameter). When every version is refused that way the result carries
// the empty accepted set and a short classified refusal reason, with a nil
// error. Any other handshake failure (timeout, connection reset or close, dial
// error, a non-TLS peer, another alert) on any handshake, including the ALPN
// one, makes the check inconclusive: TLSVersions returns no result and an error
// whose text is only the classified short reason.
func TLSVersions(ctx context.Context, request TLSVersionsRequest) (result.TLSVersions, error) {
	if !ValidWireSNI(request.SNI) {
		return result.TLSVersions{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid TLS SNI server name (length %d)", len(request.SNI)), nil)
	}
	if request.Timeout <= 0 {
		request.Timeout = defaultTimeout
	}
	accepted := make([]string, 0, len(tlsProtocolVersions))
	var lowestAccepted uint16
	var refusalErr error
	for _, candidate := range tlsProtocolVersions {
		if request.BeforeHandshake != nil {
			if err := request.BeforeHandshake(ctx); err != nil {
				return result.TLSVersions{}, err
			}
		}
		err := handshakeTLSVersion(ctx, request.Endpoint, request.SNI, candidate.version, request.Timeout)
		if err == nil {
			if lowestAccepted == 0 {
				lowestAccepted = candidate.version
			}
			accepted = append(accepted, candidate.name)
			continue
		}
		if ctx.Err() != nil {
			return result.TLSVersions{}, ctx.Err()
		}
		if !tlsRefusalAlert(err) {
			return result.TLSVersions{}, &tlsVersionProbeError{reason: classifyTLSRefusal(err), cause: err}
		}
		if refusalErr == nil {
			refusalErr = err
		}
	}
	// No version accepted: no handshake can complete, so no protocol is
	// negotiated and the extra handshake is skipped.
	if lowestAccepted == 0 {
		return result.TLSVersions{Accepted: accepted, Refusal: classifyTLSRefusal(refusalErr), ALPNNegotiated: "none"}, nil
	}
	if request.BeforeHandshake != nil {
		if err := request.BeforeHandshake(ctx); err != nil {
			return result.TLSVersions{}, err
		}
	}
	alpn, err := handshakeALPN(ctx, request.Endpoint, request.SNI, lowestAccepted, request.Timeout)
	if err != nil {
		if ctx.Err() != nil {
			return result.TLSVersions{}, ctx.Err()
		}
		return result.TLSVersions{}, &tlsVersionProbeError{reason: classifyTLSRefusal(err), cause: err}
	}
	return result.TLSVersions{Accepted: accepted, ALPNNegotiated: alpn}, nil
}

const (
	tlsAlertHandshakeFailure     tls.AlertError = 40
	tlsAlertIllegalParameter     tls.AlertError = 47
	tlsAlertProtocolVersion      tls.AlertError = 70
	tlsAlertInsufficientSecurity tls.AlertError = 71
)

// tlsRefusalAlert reports whether err is a TLS alert that means the server
// refused the offered protocol version. Any other alert, timeout, close or I/O
// failure does not prove the version is unsupported.
func tlsRefusalAlert(err error) bool {
	var alert tls.AlertError
	if errors.As(err, &alert) {
		switch alert {
		case tlsAlertHandshakeFailure, tlsAlertIllegalParameter, tlsAlertProtocolVersion, tlsAlertInsufficientSecurity:
			return true
		}
		return false
	}
	// A remote alert from crypto/tls over net.Conn is a *net.OpError whose Err
	// is the package's unexported alert type; it is not a tls.AlertError, and
	// the standard library exports no other way to tell which alert arrived.
	// This is the one place the project matches an error text (an exception to
	// CONVENTIONS.md, see ADR 0013): the tests in tls_versions_test.go run
	// against a real crypto/tls server, so a changed alert text in a Go upgrade
	// fails them instead of silently turning refusals into inconclusive runs.
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "remote error" && opErr.Err != nil {
		switch opErr.Err.Error() {
		case "tls: protocol version not supported", "tls: handshake failure", "tls: insufficient security level", "tls: illegal parameter":
			return true
		}
	}
	return false
}

// remoteTLSAlert reports whether err carries any TLS alert, including the
// unexported remote alert of crypto/tls over net.Conn.
func remoteTLSAlert(err error) bool {
	var alert tls.AlertError
	if errors.As(err, &alert) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "remote error" && opErr.Err != nil && strings.HasPrefix(opErr.Err.Error(), "tls: ")
}

// tlsVersionProbeError carries only the classified short reason as its text;
// the cause stays wrapped for errors.Is and errors.As classification.
type tlsVersionProbeError struct {
	reason string
	cause  error
}

func (e *tlsVersionProbeError) Error() string { return e.reason }

func (e *tlsVersionProbeError) Unwrap() error { return e.cause }

func handshakeTLSVersion(ctx context.Context, target endpoint.Endpoint, sni string, version uint16, timeout time.Duration) error {
	_, err := dialTLSHandshake(ctx, target, timeout, func() *tls.Config {
		return probeTLSConfig(sni, version, version)
	})
	return err
}

// handshakeALPN offers h2 and http/1.1 on a handshake that allows every
// version from minVersion (the lowest version the endpoint accepted, so a
// legacy-only server still completes it) and reports the negotiated protocol,
// or "none" when the server negotiates none. Any handshake failure is an
// error; only a completed handshake is a result.
func handshakeALPN(ctx context.Context, target endpoint.Endpoint, sni string, minVersion uint16, timeout time.Duration) (string, error) {
	state, err := dialTLSHandshake(ctx, target, timeout, func() *tls.Config {
		config := probeTLSConfig(sni, minVersion, 0)
		config.NextProtos = []string{"h2", "http/1.1"}
		return config
	})
	if err != nil {
		return "", err
	}
	if state.NegotiatedProtocol == "" {
		return "none", nil
	}
	return state.NegotiatedProtocol, nil
}

func dialTLSHandshake(ctx context.Context, target endpoint.Endpoint, timeout time.Duration, config func() *tls.Config) (tls.ConnectionState, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(attemptCtx, "tcp", target.String())
	if err != nil {
		return tls.ConnectionState{}, ioFailure(attemptCtx, target.String(), "", err)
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
	tlsConn := tls.Client(conn, config())
	if err := tlsConn.HandshakeContext(attemptCtx); err != nil {
		return tls.ConnectionState{}, ioFailure(attemptCtx, target.String(), "tls handshake", err)
	}
	return tlsConn.ConnectionState(), nil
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
	var verification *tls.CertificateVerificationError
	if errors.As(err, &recordHeader) || remoteTLSAlert(err) || errors.As(err, &verification) {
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
