package gateway

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "update golden files")

// goldenInputs are the Gateway API manifests under testdata. Each one has a
// <name>.golden.json next to it holding the parsed resources.
//
// Sources: the Gateway API v1 specification
// (https://gateway-api.sigs.k8s.io/reference/spec/) for the hand-written
// fixtures; the i2g-* files are unedited output captured from ingress2gateway
// v1.2.0. VERIFY: the hand-written expectations are written from the spec, not
// captured from real ingress2gateway output.
func goldenInputs() []string {
	return []string{
		"httproute.yaml",
		"gateway.yaml",
		"list.yaml",
		"stream.yaml",
		"mixed.yaml",
		"i2g-app-root-redirect.yaml",
		"i2g-class-filter.yaml",
		"i2g-multi-regex-host.yaml",
		"i2g-rewrite-cors.yaml",
	}
}

// goldenPayload is the parsed output a golden locks: the planned resources and
// the skipped documents, both in document order.
type goldenPayload struct {
	Resources []Resource `json:"resources"`
	Skipped   []Skipped  `json:"skipped"`
}

func renderPayload(resources []Resource, skipped []Skipped) ([]byte, error) {
	if resources == nil {
		resources = []Resource{}
	}
	if skipped == nil {
		skipped = []Skipped{}
	}
	var rendered bytes.Buffer
	encoder := json.NewEncoder(&rendered)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(goldenPayload{Resources: resources, Skipped: skipped}); err != nil {
		return nil, err
	}
	return rendered.Bytes(), nil
}

func TestGoldenResources(t *testing.T) {
	for _, input := range goldenInputs() {
		t.Run(input, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join("testdata", input))
			if err != nil {
				t.Fatal(err)
			}
			resources, skipped, err := Parse(bytes.NewReader(content))
			if err != nil {
				t.Fatalf("parse %s: %v", input, err)
			}
			first, err := renderPayload(resources, skipped)
			if err != nil {
				t.Fatal(err)
			}
			repeated, repeatedSkipped, err := Parse(bytes.NewReader(content))
			if err != nil {
				t.Fatal(err)
			}
			second, err := renderPayload(repeated, repeatedSkipped)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first, second) {
				t.Fatal("parsing the same input twice produced different JSON")
			}
			path := filepath.Join("testdata", strings.TrimSuffix(input, filepath.Ext(input))+".golden.json")
			if *update {
				if err := os.WriteFile(path, first, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run `go test ./internal/gateway -update` to create it)", err)
			}
			if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), first) {
				t.Fatalf("golden mismatch for %s; run `go test ./internal/gateway -update` and review:\n%s", input, first)
			}
		})
	}
}

// TestGoldenResourcesAreNotEmpty guards against a golden that silently parses
// nothing.
func TestGoldenResourcesAreNotEmpty(t *testing.T) {
	for _, input := range goldenInputs() {
		content, err := os.ReadFile(filepath.Join("testdata", input))
		if err != nil {
			t.Fatal(err)
		}
		resources, _, err := Parse(bytes.NewReader(content))
		if err != nil {
			t.Fatalf("parse %s: %v", input, err)
		}
		if len(resources) == 0 {
			t.Fatalf("%s produced no resources", input)
		}
	}
}

// TestGoldenResourcesCiteTheirSource keeps the source visible in each fixture:
// every input file names the Gateway API specification and marks the
// expectations as not yet captured from real ingress2gateway output. A file
// captured from real ingress2gateway output carries that marker instead.
func TestGoldenResourcesCiteTheirSource(t *testing.T) {
	for _, input := range goldenInputs() {
		content, err := os.ReadFile(filepath.Join("testdata", input))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(content, []byte("# Captured with ingress2gateway")) {
			continue
		}
		if !bytes.Contains(content, []byte("https://gateway-api.sigs.k8s.io/reference/spec/")) {
			t.Fatalf("%s does not cite the Gateway API specification", input)
		}
		if !bytes.Contains(content, []byte("VERIFY:")) {
			t.Fatalf("%s does not mark the uncaptured ingress2gateway expectations", input)
		}
	}
}
