package compare

import (
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/result"
)

// Source: issue #15; the accepted TLS protocol versions are compared as sets
// and the difference names versions only one side accepts.
func TestResultsTLSVersionsAccepted(t *testing.T) {
	tests := []struct {
		name             string
		oldSets          []string
		newSets          []string
		wantDiff         bool
		wantOld, wantNew string
	}{
		{"equal sets", []string{"TLS1.2", "TLS1.3"}, []string{"TLS1.2", "TLS1.3"}, false, "", ""},
		{"order independent", []string{"TLS1.3", "TLS1.2"}, []string{"TLS1.2", "TLS1.3"}, false, "", ""},
		{"old superset", []string{"TLS1.0", "TLS1.2"}, []string{"TLS1.2"}, true, "TLS1.0", "(none)"},
		{"new superset", []string{"TLS1.2"}, []string{"TLS1.2", "TLS1.3"}, true, "(none)", "TLS1.3"},
		{"disjoint", []string{"TLS1.0", "TLS1.1"}, []string{"TLS1.3"}, true, "TLS1.0, TLS1.1", "TLS1.3"},
		{"both empty", nil, []string{}, false, "", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			oldResult := result.Result{StatusCode: 200, TLSVersionsAccepted: test.oldSets}
			newResult := result.Result{StatusCode: 200, TLSVersionsAccepted: test.newSets}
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
			if got[0].Field != "tls.versions-accepted" || got[0].Code != diag.CodeCompareTLSVersions || got[0].Path != "/" {
				t.Fatalf("difference = %+v", got[0])
			}
			if got[0].Old != test.wantOld || got[0].New != test.wantNew {
				t.Fatalf("old/new = %q/%q, want %q/%q", got[0].Old, got[0].New, test.wantOld, test.wantNew)
			}
		})
	}
}
