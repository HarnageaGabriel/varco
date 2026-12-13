package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// Source: ADR 0015 (docs/adr/0015-gateway-api-plan-input.md) and issue #128:
// run -f plans a mixed Ingress + Gateway API stream in process. The Ingress
// stays the reference of an equivalent request, so the converted /checkout
// cases are dropped in its favor and only /new-path adds cases. The fixture is
// the shared golden input testdata/plan/gateway-mixed.yaml.
func TestRunMixedManifests(t *testing.T) {
	old := startServer(t, ok200Handler)
	candidate := startServer(t, ok200Handler)
	oldAddr, newAddr := old.Listener.Addr().String(), candidate.Listener.Addr().String()
	manifest := filepath.Join("..", "..", "testdata", "plan", "gateway-mixed.yaml")
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			result := runCLI(t, []string{
				"run",
				"-f", manifest,
				// Endpoint syntax per docs/adr/0004-endpoint-syntax.md.
				"--old", oldAddr,
				"--new", newAddr,
				"--rate", "10000",
				"--concurrency", "1",
				"--quiet",
				"--format", format,
			})
			if result.exit != 0 {
				t.Fatalf("Run() = %d, want 0; stdout=%q stderr=%q", result.exit, result.stdout, result.stderr)
			}
			if result.stderr != "" {
				t.Fatalf("stderr = %q, want empty", result.stderr)
			}
			if format == "json" {
				var document runReportDoc
				if err := json.Unmarshal([]byte(result.stdout), &document); err != nil {
					t.Fatalf("JSON report is not valid: %v\n%s", err, result.stdout)
				}
				if document.SchemaVersion != 1 || document.Verdict != "EQUIVALENT" {
					t.Fatalf("schema_version = %d, verdict = %q, want 1 and EQUIVALENT", document.SchemaVersion, document.Verdict)
				}
			} else if !strings.Contains(result.stdout, "EQUIVALENT") {
				t.Fatalf("table report lacks EQUIVALENT:\n%s", result.stdout)
			}
			golden(t, "mixed-manifests."+format+".golden", normalizeOutput(result.stdout, oldAddr, newAddr))
		})
	}
}
