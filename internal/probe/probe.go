// Package probe sends constrained HTTP probes directly to numeric endpoints.
package probe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HarnageaGabriel/varco/internal/clock"
	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/endpoint"
	"github.com/HarnageaGabriel/varco/internal/result"
)

const (
	defaultMaxBodyBytes = int64(256 << 20)
	defaultTimeout      = 10 * time.Second
	maxHeaderBytes      = 64 << 10
	maxInterimResponses = 8

	maxCertificateSubjectBytes = 1024
	maxCertificateIssuerBytes  = 1024
	maxCertificateDNSNames     = 64
	maxCertificateDNSNameBytes = 253
	maxCertificateChainCerts   = 16
	certificateCutMarker       = "..."
)

var (
	errInvalidResponse     = errors.New("invalid HTTP response")
	errInvalidResponseBody = errors.New("invalid HTTP response body")
	errTooManyInterim      = errors.New("too many interim responses")
)

// Request configures one endpoint probe.
type Request struct {
	Endpoint          endpoint.Endpoint
	Scheme            string
	Host              string
	SNI               string
	Method            string
	Path              string
	Headers           []result.Header
	Timeout           time.Duration
	MaxBodyBytes      int64
	AllowUnsafeMethod bool
}

// Do sends one HTTP/1.1 request without DNS, proxies, compression or redirect
// following. The request target is written to the wire byte-for-byte as given.
// A new connection is opened per probe and closed afterwards (intentional: a
// probe must not share connection state with another endpoint or path).
func Do(ctx context.Context, request Request) (result.Result, error) {
	method := strings.ToUpper(request.Method)
	if !ValidMethod(method) {
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid method %q", request.Method), nil)
	}
	if !safeMethod(method) && !request.AllowUnsafeMethod {
		return result.Result{}, diagnosticError(diag.CodeUnsupportedMethod, fmt.Sprintf("method %s requires --allow-unsafe-methods", method), nil)
	}
	if request.Scheme != "http" && request.Scheme != "https" {
		return result.Result{}, fmt.Errorf("unsupported scheme %q", request.Scheme)
	}
	if !ValidPath(request.Path) {
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid request path (length %d)", len(request.Path)), nil)
	}
	if !ValidHost(request.Host) {
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid host %q", request.Host), nil)
	}
	if !ValidWireSNI(request.SNI) {
		// The SNI of a plan or manifest case goes on the wire as the TLS
		// server name, so it is checked like the host. The value itself is
		// not echoed: it may carry the bytes that made it invalid.
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid TLS SNI server name (length %d)", len(request.SNI)), nil)
	}
	override, headers, err := hostOverride(request.Headers)
	if err != nil {
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, err.Error(), nil)
	}
	if override != "" {
		if !ValidHost(override) {
			return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid Host override %q", override), nil)
		}
		// The prober owns the Host line: a planned override replaces it so
		// exactly one Host header is sent.
		request.Host = override
	}
	request.Headers = headers
	upgrade := wantUpgrade(request.Headers)
	if upgrade && !hasHeaderValue(request.Headers, "Upgrade") {
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, "request header Connection: Upgrade requires a non-empty Upgrade header", nil)
	}
	for _, header := range request.Headers {
		if CredentialHeader(header.Name) {
			return result.Result{}, diagnosticError(diag.CodeInvalidFlag, "credential request headers are not allowed", nil)
		}
		if !ValidHeaderName(header.Name) {
			return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("request header %q is not allowed", header.Name), nil)
		}
		if strings.EqualFold(header.Name, "Connection") {
			if !upgradeConnection(header.Values) {
				return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("request header %q is not allowed", header.Name), nil)
			}
			continue
		}
		if ForbiddenHeader(header.Name) {
			return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("request header %q is not allowed", header.Name), nil)
		}
		for _, value := range header.Values {
			if !ValidHeaderValue(value) {
				return result.Result{}, diagnosticError(diag.CodeInvalidFlag, fmt.Sprintf("invalid value for request header %s", header.Name), nil)
			}
		}
	}

	if request.Timeout <= 0 {
		request.Timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, request.Timeout)
	defer cancel()
	maxBodyBytes := request.MaxBodyBytes
	if maxBodyBytes == 0 {
		maxBodyBytes = defaultMaxBodyBytes
	}
	if maxBodyBytes < 0 {
		return result.Result{}, diagnosticError(diag.CodeInvalidFlag, "maximum body bytes must not be negative", nil)
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", request.Endpoint.String())
	if err != nil {
		return result.Result{}, ioFailure(ctx, request.Endpoint.String(), "", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			_ = conn.Close()
		}
	})
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	rw := conn
	var state *tls.ConnectionState
	if request.Scheme == "https" {
		tlsConn := tls.Client(conn, probeTLSConfig(request.SNI, tls.VersionTLS10, 0))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return result.Result{}, ioFailure(ctx, request.Endpoint.String(), "tls handshake", err)
		}
		connectionState := tlsConn.ConnectionState()
		state = &connectionState
		rw = tlsConn
	}
	if _, err := io.WriteString(rw, buildRequest(method, request, upgrade)); err != nil {
		return result.Result{}, ioFailure(ctx, request.Endpoint.String(), "write request", err)
	}
	response, err := readResponse(rw, method) //nolint:bodyclose // body is consumed by capture; the connection is closed by defer conn.Close.
	if err != nil {
		if errors.Is(err, errTooManyInterim) {
			return result.Result{}, fmt.Errorf("probe %s: too many interim responses", request.Endpoint.String())
		}
		return result.Result{}, ioFailure(ctx, request.Endpoint.String(), "read response", err)
	}
	captured, err := capture(response, state, maxBodyBytes)
	if err != nil {
		return result.Result{}, ioFailure(ctx, request.Endpoint.String(), "", err)
	}
	return captured, nil
}

func readResponse(source io.Reader, method string) (*http.Response, error) {
	reader := bufio.NewReader(source)
	for interim := 0; ; {
		header, err := readHeaderBlock(reader)
		if err != nil {
			return nil, err
		}
		parsed, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(header)), &http.Request{Method: method}) //nolint:bodyclose // body is never drained; the caller owns the response.
		if err != nil {
			return nil, errInvalidResponse
		}
		if parsed.StatusCode < 100 || parsed.StatusCode > 599 {
			return nil, errInvalidResponse
		}
		if parsed.StatusCode >= 200 || parsed.StatusCode == http.StatusSwitchingProtocols {
			response, err := http.ReadResponse(bufio.NewReader(io.MultiReader(bytes.NewReader(header), reader)), &http.Request{Method: method}) //nolint:bodyclose // body is consumed by capture.
			if err != nil {
				return nil, errInvalidResponse
			}
			return response, nil
		}
		interim++
		if interim > maxInterimResponses {
			return nil, errTooManyInterim
		}
	}
}

func readHeaderBlock(reader *bufio.Reader) ([]byte, error) {
	var block bytes.Buffer
	for {
		fragment, err := reader.ReadSlice('\n')
		if block.Len()+len(fragment) > maxHeaderBytes {
			return nil, fmt.Errorf("response header exceeds %d bytes", maxHeaderBytes)
		}
		_, _ = block.Write(fragment)
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
		if err == nil && (bytes.Equal(fragment, []byte("\n")) || bytes.Equal(fragment, []byte("\r\n"))) {
			return block.Bytes(), nil
		}
	}
}

func buildRequest(method string, request Request, upgrade bool) string {
	var b strings.Builder
	b.WriteString(method + " " + request.Path + " HTTP/1.1\r\nHost: " + request.Host + "\r\n")
	hasUserAgent := false
	for _, header := range request.Headers {
		if strings.EqualFold(header.Name, "User-Agent") {
			hasUserAgent = true
		}
		if strings.EqualFold(header.Name, "Connection") {
			continue
		}
		for _, value := range header.Values {
			b.WriteString(header.Name + ": " + value + "\r\n")
		}
	}
	if !hasUserAgent {
		b.WriteString("User-Agent: varco\r\n")
	}
	if upgrade {
		b.WriteString("Connection: Upgrade\r\n")
	} else {
		b.WriteString("Connection: close\r\n")
	}
	b.WriteString("\r\n")
	return b.String()
}

// wantUpgrade reports whether the planned headers ask for an HTTP upgrade: a
// Connection header whose only value is Upgrade. The Upgrade header it needs is
// checked by the caller. A Connection value other than Upgrade is refused in
// the validation loop.
func wantUpgrade(headers []result.Header) bool {
	for _, header := range headers {
		if strings.EqualFold(header.Name, "Connection") && upgradeConnection(header.Values) {
			return true
		}
	}
	return false
}

func upgradeConnection(values []string) bool {
	return len(values) == 1 && strings.EqualFold(values[0], "Upgrade")
}

func hasHeaderValue(headers []result.Header, name string) bool {
	for _, header := range headers {
		if strings.EqualFold(header.Name, name) {
			for _, value := range header.Values {
				if strings.TrimSpace(value) != "" {
					return true
				}
			}
		}
	}
	return false
}

func capture(response *http.Response, state *tls.ConnectionState, maxBodyBytes int64) (result.Result, error) {
	hasher := sha256.New()
	size := int64(0)
	truncated := false
	// A 101 Switching Protocols answer has no body: the upgrade is captured from
	// its headers and the connection is closed immediately, without reading a
	// body or sending a frame. Reading the body would block on a kept-open
	// connection.
	if response.StatusCode != http.StatusSwitchingProtocols {
		var err error
		size, err = io.Copy(hasher, io.LimitReader(response.Body, maxBodyBytes))
		if err != nil {
			return result.Result{}, errInvalidResponseBody
		}
		if size == maxBodyBytes {
			var extra [1]byte
			n, readErr := response.Body.Read(extra[:])
			if n > 0 {
				truncated = true
			} else if readErr != nil && !errors.Is(readErr, io.EOF) {
				return result.Result{}, errInvalidResponseBody
			}
		}
	}
	headers := canonicalHeaders(response.Header)
	for _, trailer := range canonicalHeaders(response.Trailer) {
		trailer.Name = "Trailer:" + trailer.Name
		headers = append(headers, trailer)
	}
	sort.Slice(headers, func(i, j int) bool { return headers[i].Name < headers[j].Name })
	captured := result.Result{StatusCode: response.StatusCode, Headers: headers, BodySHA256: hex.EncodeToString(hasher.Sum(nil)), BodySize: size, Truncated: truncated}
	if state != nil {
		captured.TLSVersion = tls.VersionName(state.Version)
		captured.CipherSuite = tls.CipherSuiteName(state.CipherSuite)
		captured.ALPN = state.NegotiatedProtocol
		if len(state.PeerCertificates) != 0 {
			captured.Certificate = captureCertificate(state.PeerCertificates)
		}
	}
	return captured, nil
}

func captureCertificate(peer []*x509.Certificate) *result.Certificate {
	leaf := peer[0]
	fingerprint := sha256.Sum256(leaf.Raw)
	dnsNames := captureDNSNames(leaf.DNSNames)
	return &result.Certificate{
		Subject:     truncateCertificateText(leaf.Subject.String(), maxCertificateSubjectBytes),
		Issuer:      truncateCertificateText(leaf.Issuer.String(), maxCertificateIssuerBytes),
		Serial:      leaf.SerialNumber.Text(16),
		NotBefore:   leaf.NotBefore,
		NotAfter:    leaf.NotAfter,
		Fingerprint: hex.EncodeToString(fingerprint[:]),
		DNSNames:    dnsNames,
		Chain:       captureCertificateChain(peer),
	}
}

// captureCertificateChain captures the peer chain in handshake order (leaf
// first), bounded like the DNS names so a hostile chain cannot grow the
// report without limit.
func captureCertificateChain(peer []*x509.Certificate) []result.ChainCertificate {
	limit := len(peer)
	cut := false
	if limit > maxCertificateChainCerts {
		limit = maxCertificateChainCerts
		cut = true
	}
	captured := make([]result.ChainCertificate, limit, limit+1)
	for i, certificate := range peer[:limit] {
		fingerprint := sha256.Sum256(certificate.Raw)
		captured[i] = result.ChainCertificate{
			Subject:     truncateCertificateText(certificate.Subject.String(), maxCertificateSubjectBytes),
			Issuer:      truncateCertificateText(certificate.Issuer.String(), maxCertificateIssuerBytes),
			Fingerprint: hex.EncodeToString(fingerprint[:]),
		}
	}
	if cut {
		return append(captured, result.ChainCertificate{Subject: fmt.Sprintf("%s+%d more", certificateCutMarker, len(peer)-limit)})
	}
	return captured
}

func captureDNSNames(names []string) []string {
	limit := len(names)
	cut := false
	if limit > maxCertificateDNSNames {
		limit = maxCertificateDNSNames
		cut = true
	}
	captured := make([]string, limit, limit+1)
	for i := range captured {
		captured[i] = truncateCertificateText(names[i], maxCertificateDNSNameBytes)
	}
	if cut {
		return append(captured, fmt.Sprintf("%s+%d more", certificateCutMarker, len(names)-limit))
	}
	sort.Strings(captured)
	return captured
}

func truncateCertificateText(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := maxBytes - len(certificateCutMarker)
	for cut > 0 && !utf8.ValidString(value[:cut]) {
		cut--
	}
	return value[:cut] + certificateCutMarker
}

func canonicalHeaders(headers http.Header) []result.Header {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, http.CanonicalHeaderKey(name))
	}
	sort.Strings(names)
	resultHeaders := make([]result.Header, 0, len(names))
	for _, name := range names {
		resultHeaders = append(resultHeaders, result.Header{Name: name, Values: append([]string(nil), headers.Values(name)...)})
	}
	return resultHeaders
}

func safeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// CredentialHeader reports whether name is a request header that may carry
// credentials. The list is best effort: custom credential headers outside it
// are not detected and remain the caller's responsibility.
func CredentialHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Authorization", "Cookie", "Proxy-Authorization", "X-Api-Key", "X-Auth-Token", "Private-Token", "Api-Key":
		return true
	}
	return false
}

// ForbiddenHeader reports headers the prober owns and callers may not set.
func ForbiddenHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Host", "Content-Length", "Transfer-Encoding", "Trailer", "Connection":
		return true
	}
	return false
}

// hostOverride separates the planned Host header override of the host-variant
// family (docs/adr/0005-plan-case-families.md) from the other request headers,
// so the prober writes exactly one Host line per request. The override value is
// validated like a case host before it replaces the probe's Host.
func hostOverride(headers []result.Header) (string, []result.Header, error) {
	if len(headers) == 0 {
		return "", headers, nil
	}
	override := ""
	sawHost := false
	kept := make([]result.Header, 0, len(headers))
	for _, header := range headers {
		if !strings.EqualFold(header.Name, "Host") {
			kept = append(kept, header)
			continue
		}
		if sawHost {
			return "", nil, fmt.Errorf("at most one Host header override is allowed")
		}
		sawHost = true
		if len(header.Values) != 1 {
			return "", nil, fmt.Errorf("the Host header override carries exactly one value")
		}
		override = header.Values[0]
	}
	if sawHost && override == "" {
		return "", nil, fmt.Errorf("the Host header override must not be empty")
	}
	return override, kept, nil
}

// ValidHeaderName reports whether name is an RFC 9110 token.
func ValidHeaderName(name string) bool { return validToken(name) }

// ValidMethod reports whether method is an RFC 9110 token, the shape a
// request method must have to go on the wire. It says nothing about whether
// the method is safe to run: that is the run command's own rule.
func ValidMethod(method string) bool { return validToken(method) }

// ValidHeaderValue rejects control bytes (including CR, LF and NUL) except tab.
func ValidHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		if c := value[i]; (c < 0x20 && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}

// ValidPath accepts an origin-form request target starting with "/" and
// containing no space, control or DEL bytes. It is otherwise sent verbatim.
func ValidPath(path string) bool {
	if !strings.HasPrefix(path, "/") {
		return false
	}
	for i := 0; i < len(path); i++ {
		if c := path[i]; c <= 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// ValidHost rejects empty hosts and bytes that could alter the request framing
// or be read as URL structure: whitespace, controls, / ? # @ and backslash.
func ValidHost(host string) bool {
	if host == "" {
		return false
	}
	for i := 0; i < len(host); i++ {
		if c := host[i]; c <= 0x20 || c == 0x7f || strings.IndexByte(`/?#@\`, c) >= 0 {
			return false
		}
	}
	return true
}

// ValidSNI accepts an IP address or DNS hostname without a port.
func ValidSNI(name string) bool {
	if net.ParseIP(name) != nil {
		return true
	}
	if name == "" || len(name) > 253 || strings.ContainsAny(name, ":[]") {
		return false
	}
	name = strings.TrimSuffix(name, ".")
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// ValidWireSNI reports whether name may be sent as the TLS server name of a
// probe. It is deliberately more permissive than ValidSNI, which guards the
// --sni flag: a plan or a manifest may carry a host with an underscore in a
// label, and such a host must still be probeable. It accepts letters, digits,
// hyphen, underscore and dot labels, and an IP literal, which the TLS client
// never puts in the SNI extension. It rejects the bytes that could change the
// structure of the request: control bytes, whitespace, a colon, a slash, an at
// sign, and names longer than 253 bytes.
func ValidWireSNI(name string) bool {
	if name == "" {
		return true
	}
	if len(name) > 253 {
		return false
	}
	if net.ParseIP(name) != nil {
		return true
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func validToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0 {
			continue
		}
		return false
	}
	return true
}

// ioFailure reports an I/O error from a probe, preferring the probe context's
// own error when it is already done. Cancellation and deadlines must surface as
// such rather than as a closed connection or a bare socket error.
func ioFailure(ctx context.Context, endpointName, stage string, err error) error {
	ctxErr := ctx.Err()
	// The socket deadline can fire before the context's own timer, so a
	// passed deadline is a timeout even while ctx.Err() is still nil.
	if ctxErr == nil {
		if deadline, ok := ctx.Deadline(); ok && !(clock.Real{}).Now().Before(deadline) {
			ctxErr = context.DeadlineExceeded
		}
	}
	if ctxErr != nil {
		err = ctxErr
	}
	if stage == "" {
		return fmt.Errorf("probe %s: %w", endpointName, err)
	}
	return fmt.Errorf("probe %s: %s: %w", endpointName, stage, err)
}

func diagnosticError(code diag.Code, message string, cause error) error {
	diagnostic, err := diag.New(code, message)
	if err != nil {
		return err
	}
	return &diag.Error{Diagnostic: diagnostic, Cause: cause}
}

// probeTLSConfig is the one TLS client configuration of every probe handshake:
// probes capture certificates and accept old protocols; they do not assert
// trust. A zero maxVersion leaves the maximum to crypto/tls.
func probeTLSConfig(sni string, minVersion, maxVersion uint16) *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // probes capture certificates and accept old protocols; they do not assert trust.
		MinVersion:         minVersion,
		MaxVersion:         maxVersion,
		ServerName:         sni,
		NextProtos:         []string{"http/1.1"},
	}
}
