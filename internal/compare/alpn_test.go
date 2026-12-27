package compare

import (
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/result"
)

// Source: issue #16; the negotiated ALPN protocol is compared as
// alpn.negotiated under VAR-CMP-0010.
func TestResultsALPNNegotiated(t *testing.T) {
	tests := []struct {
		name             string
		oldProtocol      string
		newProtocol      string
		wantDiff         bool
		wantOld, wantNew string
	}{
		{"equal h2", "h2", "h2", false, "", ""},
		{"equal http/1.1", "http/1.1", "http/1.1", false, "", ""},
		{"equal none", "none", "none", false, "", ""},
		{"old h2 new http/1.1", "h2", "http/1.1", true, "h2", "http/1.1"},
		{"old h2 new none", "h2", "none", true, "h2", "none"},
		{"old none new http/1.1", "none", "http/1.1", true, "none", "http/1.1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			oldResult := result.Result{StatusCode: 200, ALPNNegotiated: test.oldProtocol}
			newResult := result.Result{StatusCode: 200, ALPNNegotiated: test.newProtocol}
			got := Results("/", oldResult, newResult, nil, BodyPolicyHash)
			if !test.wantDiff {
				if len(got) != 0 {
					t.Fatalf("got differences %+v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("got %d differences, want 1: %+v", len(got), got)
			}
			if got[0].Field != "alpn.negotiated" || got[0].Code != diag.CodeCompareALPN || got[0].Path != "/" {
				t.Fatalf("difference = %+v", got[0])
			}
			if got[0].Old != test.wantOld || got[0].New != test.wantNew {
				t.Fatalf("old/new = %q/%q, want %q/%q", got[0].Old, got[0].New, test.wantOld, test.wantNew)
			}
		})
	}
}
