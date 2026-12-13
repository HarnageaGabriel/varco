package compare

import (
	"testing"
	"time"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/result"
)

func TestResults(t *testing.T) {
	cert := &result.Certificate{Subject: "s", Issuer: "i", NotAfter: time.Unix(1, 0), Fingerprint: "f", DNSNames: []string{"a"}}
	base := result.Result{
		StatusCode: 200, TLSVersion: "TLS 1.3", BodySHA256: "a", BodySize: 1, Certificate: cert,
		Headers: []result.Header{{Name: "Location", Values: []string{"/a"}}, {Name: "Server", Values: []string{"old"}}},
	}
	tests := []struct {
		name      string
		mutate    func(*result.Result)
		ignore    []string
		wantField string
		wantCount int
	}{
		{name: "identical", mutate: func(*result.Result) {}, wantCount: 0},
		{name: "status", mutate: func(r *result.Result) { r.StatusCode = 404 }, wantField: "status", wantCount: 1},
		{name: "location", mutate: func(r *result.Result) { r.Headers[0].Values[0] = "/b" }, wantField: "header.location", wantCount: 1},
		{name: "ignored location", mutate: func(r *result.Result) { r.Headers[0].Values[0] = "/b" }, ignore: []string{"LOCATION"}, wantCount: 0},
		{name: "noise", mutate: func(r *result.Result) { r.Headers[1].Values[0] = "new" }, wantCount: 0},
		{name: "body", mutate: func(r *result.Result) { r.BodySHA256 = "b" }, wantField: "body", wantCount: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotNew := base
			gotNew.Headers = []result.Header{{Name: "Location", Values: []string{"/a"}}, {Name: "Server", Values: []string{"old"}}}
			test.mutate(&gotNew)
			got := Results("/", base, gotNew, test.ignore, BodyPolicyHash)
			if len(got) != test.wantCount {
				t.Fatalf("Results() = %#v", got)
			}
			if len(got) != 0 && got[0].Field != test.wantField {
				t.Fatalf("field = %q, want %q", got[0].Field, test.wantField)
			}
		})
	}
}

// Source: GitHub issue #108. A dropped or changed Vary/Cache-Control header is
// a cache regression, so both are compared like the security headers.
func TestResultsCacheHeaders(t *testing.T) {
	with := func(name string, values ...string) result.Result {
		return result.Result{StatusCode: 200, Headers: []result.Header{{Name: name, Values: values}}}
	}
	absent := result.Result{StatusCode: 200}
	tests := []struct {
		name     string
		old, new result.Result
		field    string
		diffs    int
	}{
		{"vary equal", with("Vary", "Origin"), with("Vary", "Origin"), "", 0},
		{"vary differs", with("Vary", "Origin"), with("Vary", "Accept-Encoding"), "header.vary", 1},
		{"vary absent vs present", absent, with("Vary", "Origin"), "header.vary", 1},
		{"vary present vs absent", with("Vary", "Origin"), absent, "header.vary", 1},
		{"cache-control equal", with("Cache-Control", "public, max-age=60"), with("Cache-Control", "public, max-age=60"), "", 0},
		{"cache-control differs", with("Cache-Control", "public, max-age=60"), with("Cache-Control", "no-store"), "header.cache-control", 1},
		{"cache-control absent vs present", absent, with("Cache-Control", "no-store"), "header.cache-control", 1},
		{"cache-control present vs absent", with("Cache-Control", "no-store"), absent, "header.cache-control", 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := Results("/", test.old, test.new, nil, BodyPolicyNone)
			if len(got) != test.diffs {
				t.Fatalf("Results() = %#v", got)
			}
			if test.diffs == 1 && (got[0].Field != test.field || got[0].Code != diag.CodeCompareHeader) {
				t.Fatalf("got[0] = %#v", got[0])
			}
		})
	}
}

// Source: GitHub issue #113. A changed intermediate chain is a
// certificate.chain difference under VAR-CMP-0005 while the leaf fields stay
// equal; identical chains emit nothing. A self-signed root sent or omitted is
// not a difference, but a self-signed leaf and the cut marker are compared.
func TestResultsCertificateChain(t *testing.T) {
	leaf := result.ChainCertificate{Subject: "leaf", Issuer: "intermediate", Fingerprint: "f1"}
	intermediate := result.ChainCertificate{Subject: "intermediate", Issuer: "root", Fingerprint: "f2"}
	other := result.ChainCertificate{Subject: "intermediate", Issuer: "root", Fingerprint: "f3"}
	root := result.ChainCertificate{Subject: "root", Issuer: "root", Fingerprint: "f4"}
	selfSignedLeaf := result.ChainCertificate{Subject: "self", Issuer: "self", Fingerprint: "f5"}
	otherSelfSignedLeaf := result.ChainCertificate{Subject: "self2", Issuer: "self2", Fingerprint: "f6"}
	marker := result.ChainCertificate{Subject: "...+3 more"}
	with := func(chain ...result.ChainCertificate) result.Result {
		return result.Result{StatusCode: 200, Certificate: &result.Certificate{Subject: "leaf", Issuer: "intermediate", Fingerprint: "f1", Chain: chain}}
	}
	tests := []struct {
		name     string
		old, new result.Result
		diffs    int
	}{
		{"identical chain", with(leaf, intermediate), with(leaf, intermediate), 0},
		{"changed intermediate", with(leaf, intermediate), with(leaf, other), 1},
		{"dropped intermediate", with(leaf, intermediate), with(leaf), 1},
		{"reordered chain", with(leaf, intermediate), with(intermediate, leaf), 1},
		{"root present vs absent", with(leaf, intermediate, root), with(leaf, intermediate), 0},
		{"root absent vs present", with(leaf, intermediate), with(leaf, intermediate, root), 0},
		{"self-signed leaf changed", with(selfSignedLeaf), with(otherSelfSignedLeaf), 1},
		{"cut marker kept", with(leaf, intermediate, marker), with(leaf, intermediate), 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := Results("/", test.old, test.new, nil, BodyPolicyNone)
			if len(got) != test.diffs {
				t.Fatalf("Results() = %#v", got)
			}
			if test.diffs == 1 && (got[0].Field != "certificate.chain" || got[0].Code != diag.CodeCompareCertificate) {
				t.Fatalf("got[0] = %#v", got[0])
			}
		})
	}
}

// Source: docs/run.md --body; the three policies parse and anything else is a
// configuration error.
func TestParseBodyPolicy(t *testing.T) {
	tests := []struct {
		value string
		want  BodyPolicy
		ok    bool
	}{
		{"2xx", BodyPolicy2xx, true},
		{"hash", BodyPolicyHash, true},
		{"none", BodyPolicyNone, true},
		{"bad", "", false},
		{"", "", false},
	}
	for _, test := range tests {
		got, err := ParseBodyPolicy(test.value)
		if got != test.want || (err == nil) != test.ok {
			t.Fatalf("ParseBodyPolicy(%q) = (%q, %v), want (%q, ok=%t)", test.value, got, err, test.want, test.ok)
		}
	}
}

// Source: docs/run.md --body; the policy decides when the body hash is compared,
// so a controller's own 404/5xx page is not compared by default.
func TestCompareBodyPolicy(t *testing.T) {
	tests := []struct {
		name        string
		policy      BodyPolicy
		oldStatus   int
		newStatus   int
		wantCompare bool
	}{
		{"default compares equal 2xx", "", 200, 200, true},
		{"2xx skips differing 2xx", BodyPolicy2xx, 200, 201, false},
		{"2xx skips non-2xx", BodyPolicy2xx, 404, 404, false},
		{"hash always compares", BodyPolicyHash, 404, 500, true},
		{"none never compares", BodyPolicyNone, 200, 200, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := compareBody(test.policy, result.Result{StatusCode: test.oldStatus}, result.Result{StatusCode: test.newStatus})
			if got != test.wantCompare {
				t.Fatalf("compareBody() = %t, want %t", got, test.wantCompare)
			}
		})
	}
}
