package schematest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/HarnageaGabriel/varco/internal/policy"
)

// exceptionsExamples are the docs that show exceptions files.
var exceptionsExampleDocs = []string{
	"../../docs/run.md",
	"../../docs/cookbook.md",
	"../../docs/ci.md",
	"../../docs/troubleshooting.md",
}

// exceptionsTestdata are the checked-in exceptions files.
var exceptionsTestdata = []string{
	"../../testdata/e2e/exceptions*.yaml",
	"../../testdata/demo/exceptions.yaml",
}

// TestExceptionsExamplesMatchSchemaAndParser checks every exceptions example in
// the docs and testdata parses with internal/policy and matches the schema.
func TestExceptionsExamplesMatchSchemaAndParser(t *testing.T) {
	schema := loadSchemaOrFail(t, exceptionsSchemaPath)
	examples := exceptionsExamples(t)
	if len(examples) < 5 {
		t.Fatalf("found %d exceptions examples, want at least 5", len(examples))
	}
	for _, example := range examples {
		t.Run(example.name, func(t *testing.T) {
			if _, err := policy.Load([]byte(example.content)); err != nil {
				t.Fatalf("policy.Load rejected the example: %v", err)
			}
			problems := schema.validate(decodeYAML(t, example.content))
			if len(problems) != 0 {
				t.Fatalf("the schema rejected the example:\n%s", formatProblems(problems))
			}
		})
	}
}

// TestExceptionsSchemaAgreesWithParser checks the schema and the parser agree on
// the required fields, known property names, types, the version and the date
// shape. Checks only the parser can make (unique ids, valid globs, real calendar
// dates) are described in the schema and not listed here.
func TestExceptionsSchemaAgreesWithParser(t *testing.T) {
	schema := loadSchemaOrFail(t, exceptionsSchemaPath)
	for _, test := range []struct {
		name    string
		content string
		valid   bool
	}{
		{name: "minimal", content: "version: 1\n", valid: true},
		{name: "empty list", content: "version: 1\nexceptions: []\n", valid: true},
		{
			name: "full match",
			content: "version: 1\n" +
				"exceptions:\n" +
				"  - id: server-header\n" +
				"    reason: Envoy sets its own Server header\n" +
				"    expires: 2026-12-31\n" +
				"    match:\n" +
				"      host: '*.example.com'\n" +
				"      path: '/api/*'\n" +
				"      family: trailing-slash\n" +
				"      case: 3f2a9c1b04de\n" +
				"      field: 'header:Server'\n",
			valid: true,
		},
		{
			name:    "null match and expires",
			content: "version: 1\nexceptions:\n  - id: x\n    reason: r\n    expires: null\n    match: null\n",
			valid:   true,
		},
		{
			name:    "null match fields",
			content: "version: 1\nexceptions:\n  - id: x\n    reason: r\n    match:\n      host: null\n      field: null\n",
			valid:   true,
		},
		{name: "missing version", content: "exceptions: []\n", valid: false},
		{name: "wrong version", content: "version: 2\n", valid: false},
		{name: "unknown top-level key", content: "version: 1\nfuture: true\n", valid: false},
		{
			name:    "unknown exception key",
			content: "version: 1\nexceptions:\n  - id: x\n    reason: r\n    extra: true\n",
			valid:   false,
		},
		{
			name:    "unknown match key",
			content: "version: 1\nexceptions:\n  - id: x\n    reason: r\n    match:\n      extra: true\n",
			valid:   false,
		},
		{
			name:    "missing id",
			content: "version: 1\nexceptions:\n  - reason: r\n",
			valid:   false,
		},
		{
			name:    "missing reason",
			content: "version: 1\nexceptions:\n  - id: x\n",
			valid:   false,
		},
		{
			name:    "empty id",
			content: "version: 1\nexceptions:\n  - id: ''\n    reason: r\n",
			valid:   false,
		},
		{
			name:    "empty reason",
			content: "version: 1\nexceptions:\n  - id: x\n    reason: ''\n",
			valid:   false,
		},
		{
			name:    "bad date shape",
			content: "version: 1\nexceptions:\n  - id: x\n    reason: r\n    expires: 31/12/2026\n",
			valid:   false,
		},
		{
			name:    "exceptions not a list",
			content: "version: 1\nexceptions: nope\n",
			valid:   false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := policy.Load([]byte(test.content))
			parserValid := err == nil
			schemaValid := len(schema.validate(decodeYAML(t, test.content))) == 0
			if parserValid != test.valid {
				t.Fatalf("policy.Load valid = %v, want %v (err %v)", parserValid, test.valid, err)
			}
			if schemaValid != parserValid {
				t.Fatalf("schema valid = %v, parser valid = %v", schemaValid, parserValid)
			}
		})
	}
}

// exceptionsExample is one exceptions YAML document found in the docs or testdata.
type exceptionsExample struct {
	name    string
	content string
}

// exceptionsExamples collects the YAML examples with exceptions: from the docs
// and every checked-in testdata exceptions file.
func exceptionsExamples(t *testing.T) []exceptionsExample {
	t.Helper()
	var examples []exceptionsExample
	for _, path := range exceptionsExampleDocs {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for index, block := range yamlFencedBlocks(string(content)) {
			if !strings.Contains(block, "exceptions:") {
				continue
			}
			examples = append(examples, exceptionsExample{
				name:    path + "#yaml-" + strconv.Itoa(index),
				content: block,
			})
		}
	}
	for _, pattern := range exceptionsTestdata {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) == 0 {
			t.Fatalf("no exceptions testdata matched %s", pattern)
		}
		for _, path := range paths {
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			examples = append(examples, exceptionsExample{name: path, content: string(content)})
		}
	}
	return examples
}

// yamlFencedBlocks returns the bodies of the ```yaml fenced code blocks.
func yamlFencedBlocks(markdown string) []string {
	var blocks []string
	var current []string
	inBlock := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			if trimmed == "```yaml" {
				inBlock = true
				current = nil
			}
			continue
		}
		if trimmed == "```" {
			blocks = append(blocks, strings.Join(current, "\n"))
			inBlock = false
			continue
		}
		current = append(current, line)
	}
	return blocks
}

// decodeYAML decodes one YAML document for the schema validator. YAML resolves
// unquoted dates to time.Time; the schema describes them as strings, so they
// are rendered back to YYYY-MM-DD.
func decodeYAML(t *testing.T, content string) any {
	t.Helper()
	var document any
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		t.Fatalf("cannot decode YAML: %v", err)
	}
	return yamlForSchema(document)
}

func yamlForSchema(value any) any {
	switch typed := value.(type) {
	case time.Time:
		// A date-only scalar is a string for the schema; anything with a time
		// keeps its full form so the pattern rejects it like the parser does.
		if typed.Equal(typed.Truncate(24 * time.Hour)) {
			return typed.Format("2006-01-02")
		}
		return typed.Format(time.RFC3339)
	case map[string]any:
		for name, item := range typed {
			typed[name] = yamlForSchema(item)
		}
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = yamlForSchema(item)
		}
		return typed
	default:
		return value
	}
}
