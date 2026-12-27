// Package result defines value types shared by probing and pure comparison.
package result

import "time"

// Header is one canonical response header and its ordered values.
type Header struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

// ChainCertificate is one certificate of the peer chain, reduced to the
// fields that identify it.
type ChainCertificate struct {
	Subject     string `json:"subject"`
	Issuer      string `json:"issuer"`
	Fingerprint string `json:"sha256_fingerprint"`
}

// Certificate describes the peer leaf certificate.
type Certificate struct {
	Subject     string             `json:"subject"`
	Issuer      string             `json:"issuer"`
	Serial      string             `json:"serial"`
	NotBefore   time.Time          `json:"not_before"`
	NotAfter    time.Time          `json:"not_after"`
	Fingerprint string             `json:"sha256_fingerprint"`
	DNSNames    []string           `json:"dns_sans"`
	Chain       []ChainCertificate `json:"chain"`
}

// TLSVersions is what one handshake-only probe observed: the ordered TLS
// protocol versions the endpoint accepted, or a short classified refusal reason
// when it accepted none, and the ALPN protocol negotiated by a separate
// handshake (h2, http/1.1 or none). Raw handshake error text never goes here.
type TLSVersions struct {
	Accepted       []string `json:"tls_versions_accepted"`
	Refusal        string   `json:"tls_versions_refusal,omitempty"`
	ALPNNegotiated string   `json:"alpn_negotiated,omitempty"`
}

// Result is the captured response from one probe.
type Result struct {
	StatusCode          int          `json:"status_code"`
	Headers             []Header     `json:"headers"`
	TLSVersion          string       `json:"tls_version,omitempty"`
	TLSVersionsAccepted []string     `json:"tls_versions_accepted,omitempty"`
	ALPNNegotiated      string       `json:"alpn_negotiated,omitempty"`
	CipherSuite         string       `json:"cipher_suite,omitempty"`
	ALPN                string       `json:"alpn,omitempty"`
	Certificate         *Certificate `json:"certificate,omitempty"`
	BodySHA256          string       `json:"body_sha256"`
	BodySize            int64        `json:"body_size"`
	Truncated           bool         `json:"truncated"`
}
