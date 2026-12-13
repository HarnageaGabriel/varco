package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/varco/internal/ingress"
)

// planInputDir is the shared manifest corpus. Sources: the ingress-nginx
// retirement guidance
// https://kubernetes.io/blog/2026/02/27/ingress-nginx-before-you-migrate and
// docs/adr/0005-plan-case-families.md.
func planInputDir() string { return filepath.Join("..", "..", "testdata", "plan") }

func runPlanCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(append([]string{"plan"}, args...), strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// TestPlanJSONMatchesGolden ties the CLI to the plan package: the JSON for each
// golden input must equal the committed golden file.
func TestPlanJSONMatchesGolden(t *testing.T) {
	for _, name := range []string{
		"multi-regex-host.yaml",
		"rewrite-cors.yaml",
		"wildcard-unsupported.yaml",
		"app-root-redirect.yaml",
		"list-and-others.json",
		"hostless.yaml",
		"gateway-routes.yaml",
		"gateway-mixed.yaml",
		"gateway-unsupported.yaml",
	} {
		t.Run(name, func(t *testing.T) {
			input := filepath.Join(planInputDir(), name)
			goldenPath := filepath.Join(planInputDir(), strings.TrimSuffix(name, filepath.Ext(name))+".golden.json")
			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatal(err)
			}
			code, stdout, stderr := runPlanCLI(t, "", "-f", input, "--format", "json")
			if code != 0 {
				t.Fatalf("exit code = %d; stderr = %q", code, stderr)
			}
			if stdout != string(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
				t.Fatalf("plan JSON for %s differs from %s:\n%s", name, goldenPath, stdout)
			}
		})
	}
}

func TestPlanTableOutput(t *testing.T) {
	input := filepath.Join(planInputDir(), "wildcard-unsupported.yaml")
	code, stdout, stderr := runPlanCLI(t, "", "-f", input, "--format", "table")
	if code != 0 {
		t.Fatalf("exit code = %d; stderr = %q", code, stderr)
	}
	for _, want := range []string{"CASES 6", "varco-probe.example.com", "unmatched-route", "default-backend", "VAR-PLAN-0002", "VAR-PLAN-0004", "VAR-PLAN-0005"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table output %q does not contain %q", stdout, want)
		}
	}
}

func TestPlanReadsStdin(t *testing.T) {
	stdin := `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  namespace: piped
  name: piped
spec:
  rules:
    - host: piped.example.com
      http:
        paths:
          - path: /piped
            pathType: Prefix
`
	code, stdout, stderr := runPlanCLI(t, stdin, "-f", "-", "--format", "json")
	if code != 0 {
		t.Fatalf("exit code = %d; stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "piped.example.com") || !strings.Contains(stdout, `"/piped"`) {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestPlanWalksDirectories(t *testing.T) {
	directory := filepath.Join(planInputDir(), "dir")
	code, stdout, stderr := runPlanCLI(t, "", "-f", directory, "--format", "table")
	if code != 0 {
		t.Fatalf("exit code = %d; stderr = %q", code, stderr)
	}
	for _, want := range []string{"alpha.example.com", "beta.example.com", "gamma.example.com"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table output %q does not contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "ignored.txt") || strings.Contains(stdout, "CASES 0") {
		t.Fatalf("directory walk planned the wrong files: %q", stdout)
	}
}

func TestPlanDeduplicatesRepeatedInputs(t *testing.T) {
	input := filepath.Join(planInputDir(), "rewrite-cors.yaml")
	_, once, _ := runPlanCLI(t, "", "-f", input, "--format", "json")
	_, twice, _ := runPlanCLI(t, "", "-f", input, "-f", input, "--format", "json")
	if once != twice {
		t.Fatal("listing the same manifest twice changed the plan")
	}
}

func TestPlanDefaultHostAndClass(t *testing.T) {
	input := filepath.Join(planInputDir(), "hostless.yaml")
	code, stdout, stderr := runPlanCLI(t, "", "-f", input, "--default-host", "internal.svc", "--ingress-class", "nginx", "--format", "table")
	if code != 0 {
		t.Fatalf("exit code = %d; stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "internal.svc") {
		t.Fatalf("stdout = %q", stdout)
	}
	code, stdout, _ = runPlanCLI(t, "", "-f", input, "--default-host", "internal.svc", "--ingress-class", "traefik", "--format", "json")
	if code != 0 || !strings.Contains(stdout, `"cases": []`) {
		t.Fatalf("exit code = %d, stdout = %q", code, stdout)
	}
}

// Source: docs/plan.md; a plan with no cases warns on stderr and keeps exit
// code 0, so a wrong directory or --ingress-class is visible before a run.
func TestPlanNoCasesWarns(t *testing.T) {
	input := filepath.Join(planInputDir(), "hostless.yaml")
	for _, args := range [][]string{
		{"-f", input, "--ingress-class", "traefik", "--format", "json"},
		{"-f", t.TempDir(), "--format", "table"},
	} {
		code, stdout, stderr := runPlanCLI(t, "", args...)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
		}
		if !strings.Contains(stderr, "warning: plan produced no cases") {
			t.Fatalf("stderr = %q, want the no-cases warning", stderr)
		}
		if strings.Contains(stdout, "warning:") {
			t.Fatalf("stdout = %q, want the warning on stderr only", stdout)
		}
	}
	code, _, stderr := runPlanCLI(t, "", "-f", input, "--default-host", "internal.svc", "--format", "json")
	if code != 0 || strings.Contains(stderr, "warning: plan produced no cases") {
		t.Fatalf("code = %d, stderr = %q, want no warning for a plan with cases", code, stderr)
	}
}

func TestPlanUsageErrors(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "no input", args: nil, wantStderr: "at least one -f"},
		{name: "bad format", args: []string{"-f", filepath.Join(planInputDir(), "rewrite-cors.yaml"), "--format", "yaml"}, wantStderr: "--format must be table or json"},
		{name: "positional argument", args: []string{"manifest.yaml"}, wantStderr: "no positional arguments"},
		{name: "missing file", args: []string{"-f", filepath.Join(planInputDir(), "absent.yaml")}, wantStderr: "cannot read"},
		{name: "cluster and file", args: []string{"--from-cluster", "-f", filepath.Join(planInputDir(), "hostless.yaml")}, wantStderr: "use either --from-cluster"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr := runPlanCLI(t, "", test.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want nothing", stdout)
			}
		})
	}
}

func TestPlanClusterFlagsMutuallyExclusive(t *testing.T) {
	code, _, stderr := runPlanCLI(t, "", "--from-cluster", "-f", "-")
	if code != 2 || !strings.Contains(stderr, "VAR-CFG-0001") || !strings.Contains(stderr, "use either --from-cluster") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

func TestPlanManifestErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "extensions v1beta1", input: "reject-v1beta1.yaml.invalid"},
		{name: "malformed yaml", input: "reject-malformed.yaml.invalid"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// An explicit -f path is read whatever its extension, while a
			// directory walk only picks up manifest extensions.
			code, stdout, stderr := runPlanCLI(t, "", "-f", filepath.Join(planInputDir(), test.input))
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout = %q", code, stdout)
			}
			if !strings.Contains(stderr, "VAR-PLAN-0003") {
				t.Fatalf("stderr = %q, want a VAR-PLAN-0003 diagnostic", stderr)
			}
		})
	}
}

// TestWalkableManifest covers fix H's walk filter: only regular files with a
// manifest extension are read from a directory.
func TestWalkableManifest(t *testing.T) {
	tests := []struct {
		name string
		mode fs.FileMode
		want bool
	}{
		{name: "a.yaml", want: true},
		{name: "a.yml", want: true},
		{name: "a.json", want: true},
		{name: "a.txt", want: false},
		{name: "a.yaml", mode: fs.ModeDir, want: false},
		{name: "a.yaml", mode: fs.ModeSymlink, want: false},
		{name: "a.yaml", mode: fs.ModeNamedPipe, want: false},
	}
	for _, test := range tests {
		if got := walkableManifest(fakeDirEntry{name: test.name, mode: test.mode}); got != test.want {
			t.Fatalf("walkableManifest(%q, %v) = %v, want %v", test.name, test.mode, got, test.want)
		}
	}
}

type fakeDirEntry struct {
	name string
	mode fs.FileMode
}

func (f fakeDirEntry) Name() string               { return f.name }
func (f fakeDirEntry) IsDir() bool                { return f.mode.IsDir() }
func (f fakeDirEntry) Type() fs.FileMode          { return f.mode.Type() }
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

// TestPlanRejectsOversizedFile covers fix H: an input larger than the 8 MiB cap
// is a VAR-PLAN-0003 error, not a partial plan.
func TestPlanRejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.yaml")
	content := "#" + strings.Repeat("a", ingress.MaxInputBytes)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runPlanCLI(t, "", "-f", path)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stdout = %q", code, stdout)
	}
	if !strings.Contains(stderr, "VAR-PLAN-0003") {
		t.Fatalf("stderr = %q, want a VAR-PLAN-0003 diagnostic", stderr)
	}
}

// TestPlanBoundsEndlessStdin covers the io.LimitReader cap: an endless stream is
// cut off and rejected instead of read forever.
func TestPlanBoundsEndlessStdin(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"plan", "-f", "-"}, endlessReader{}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "VAR-PLAN-0003") {
		t.Fatalf("stderr = %q, want a VAR-PLAN-0003 diagnostic", stderr.String())
	}
}

type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestPlanHelp(t *testing.T) {
	code, _, stderr := runPlanCLI(t, "", "-h")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stderr, "-f") {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestPlanGatewayAPIInput covers issue #128 and ADR 0015
// (docs/adr/0015-gateway-api-plan-input.md): -f accepts Gateway API manifests
// beside Ingress, a v1beta1 resource is refused with exit 2, and skipped kinds
// are only reported when the input carries Gateway API resources.
func TestPlanGatewayAPIInput(t *testing.T) {
	mixedPath := filepath.Join(planInputDir(), "gateway-mixed.yaml")
	mixed, err := os.ReadFile(mixedPath)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("mixed stdin equals mixed file", func(t *testing.T) {
		// stdin is read once and fed to both parsers, so the piped plan must
		// equal the file plan byte for byte.
		fileCode, fileStdout, fileStderr := runPlanCLI(t, "", "-f", mixedPath, "--format", "json")
		code, stdout, stderr := runPlanCLI(t, string(mixed), "-f", "-", "--format", "json")
		if code != 0 || fileCode != 0 {
			t.Fatalf("exit codes = %d/%d; stderr = %q/%q", code, fileCode, stderr, fileStderr)
		}
		if stdout != fileStdout {
			t.Fatalf("stdin plan differs from file plan:\n%s", stdout)
		}
		if !strings.Contains(stdout, `"HTTPRoute prod/checkout-converted"`) || !strings.Contains(stdout, `"prod/checkout"`) {
			t.Fatalf("stdout lacks both sources:\n%s", stdout)
		}
	})

	t.Run("beta exit 2", func(t *testing.T) {
		for _, kind := range []string{"HTTPRoute", "Gateway"} {
			stdin := "apiVersion: gateway.networking.k8s.io/v1beta1\nkind: " + kind + "\nmetadata:\n  name: beta\nspec: {}\n"
			code, stdout, stderr := runPlanCLI(t, stdin, "-f", "-", "--format", "json")
			if code != 2 {
				t.Fatalf("%s: exit code = %d, want 2; stdout = %q", kind, code, stdout)
			}
			if !strings.Contains(stderr, "VAR-PLAN-0003") {
				t.Fatalf("%s: stderr = %q, want a VAR-PLAN-0003 diagnostic", kind, stderr)
			}
			if stdout != "" {
				t.Fatalf("%s: stdout = %q, want nothing", kind, stdout)
			}
		}
	})

	t.Run("findings exit 0", func(t *testing.T) {
		code, stdout, stderr := runPlanCLI(t, "", "-f", filepath.Join(planInputDir(), "gateway-unsupported.yaml"), "--format", "json")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, "VAR-PLAN-0012") {
			t.Fatalf("stdout lacks the VAR-PLAN-0012 findings:\n%s", stdout)
		}
	})

	t.Run("skipped kinds stay silent without Gateway API input", func(t *testing.T) {
		stdin := "apiVersion: v1\nkind: Service\nmetadata:\n  name: svc\n---\n" +
			"apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: app\nspec:\n  rules:\n    - host: app.example.com\n      http:\n        paths:\n          - path: /\n            pathType: Prefix\n"
		code, stdout, stderr := runPlanCLI(t, stdin, "-f", "-", "--format", "json")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
		}
		if stderr != "" || strings.Contains(stdout, "VAR-PLAN-0012") {
			t.Fatalf("Ingress-only input changed: stderr = %q, stdout = %s", stderr, stdout)
		}
	})

	t.Run("skipped kinds warn beside Gateway API input", func(t *testing.T) {
		stdin := "apiVersion: v1\nkind: Service\nmetadata:\n  name: svc\n---\n" +
			"apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: route\nspec:\n  hostnames:\n    - app.example.com\n  rules:\n    - matches:\n        - path:\n            type: PathPrefix\n            value: /\n"
		code, stdout, stderr := runPlanCLI(t, stdin, "-f", "-", "--format", "json")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, "VAR-PLAN-0012") || !strings.Contains(stdout, `"ingress": "svc"`) {
			t.Fatalf("stdout lacks the skipped-kind warning:\n%s", stdout)
		}
	})

	t.Run("ingress-class filters Ingress only", func(t *testing.T) {
		code, stdout, stderr := runPlanCLI(t, "", "-f", mixedPath, "--ingress-class", "traefik", "--format", "json")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, `"HTTPRoute prod/checkout-converted"`) {
			t.Fatalf("--ingress-class dropped the HTTPRoute cases:\n%s", stdout)
		}
		// The exclusion warning names the Ingress too, so only the case
		// sources prove the filter kept the routes and dropped the Ingress.
		var document struct {
			Cases []struct {
				Source struct {
					Ingress string `json:"ingress"`
				} `json:"source"`
			} `json:"cases"`
		}
		if err := json.Unmarshal([]byte(stdout), &document); err != nil {
			t.Fatal(err)
		}
		for _, item := range document.Cases {
			if item.Source.Ingress == "prod/checkout" {
				t.Fatalf("--ingress-class kept the filtered Ingress:\n%s", stdout)
			}
		}
		if !strings.Contains(stdout, "VAR-PLAN-0011") {
			t.Fatalf("stdout lacks the class-exclusion warning:\n%s", stdout)
		}
	})

	t.Run("no cases still warns", func(t *testing.T) {
		stdin := "apiVersion: gateway.networking.k8s.io/v1\nkind: Gateway\nmetadata:\n  name: edge\nspec:\n  gatewayClassName: envoy\n  listeners:\n    - name: http\n      port: 80\n      protocol: HTTP\n"
		code, _, stderr := runPlanCLI(t, stdin, "-f", "-", "--format", "json")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
		}
		if !strings.Contains(stderr, "warning: plan produced no cases") {
			t.Fatalf("stderr = %q, want the no-cases warning", stderr)
		}
	})

	t.Run("pair bound exit 2 without output", func(t *testing.T) {
		code, stdout, stderr := runPlanCLI(t, gatewayBoundManifest(), "-f", "-", "--format", "json")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stdout = %q", code, stdout)
		}
		if !strings.Contains(stderr, "VAR-PLAN-0003") || !strings.Contains(stderr, "prod/big") {
			t.Fatalf("stderr = %q, want the bound diagnostic naming the route", stderr)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want no empty plan", stdout)
		}
	})
}

// gatewayBoundManifest builds an HTTPRoute with 101 hostnames x 100 matches,
// above the 10000 (host, match) pair bound of internal/plan/gateway.go.
func gatewayBoundManifest() string {
	var manifest strings.Builder
	manifest.WriteString("apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  namespace: prod\n  name: big\nspec:\n  hostnames:\n")
	for i := 0; i < 101; i++ {
		fmt.Fprintf(&manifest, "    - h%d.example.com\n", i)
	}
	manifest.WriteString("  rules:\n    - matches:\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&manifest, "        - path:\n            type: PathPrefix\n            value: /p%d\n", i)
	}
	return manifest.String()
}

// Source: docs/usage.md; a route kind varco does not plan is reported even
// next to Ingress-only input, so its traffic is not silently left untested.
func TestPlanReportsUnplannedRouteKindBesideIngress(t *testing.T) {
	stdin := "apiVersion: gateway.networking.k8s.io/v1\nkind: GRPCRoute\nmetadata:\n  name: api\n"
	var stdout, stderr bytes.Buffer
	code := Run([]string{"plan", "-f", "-", "--format", "json"}, strings.NewReader(stdin), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "VAR-PLAN-0012") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
