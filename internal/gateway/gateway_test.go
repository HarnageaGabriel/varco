package gateway

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
)

// Every case cites its source: the Gateway API v1 specification
// (https://gateway-api.sigs.k8s.io/reference/spec/). VERIFY: the expectations
// are written from the spec, not captured from real ingress2gateway output
// (ingress2gateway is not available offline).
func TestParseDocuments(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		want        []Resource
		wantSkipped []Skipped
		wantErr     bool
		wantCode    diag.Code
		wantErrSub  string
	}{
		{
			name: "single v1 httproute",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  namespace: prod
  name: checkout
spec:
  hostnames:
    - shop.example.com
  parentRefs:
    - name: edge
      sectionName: https
  rules:
    - matches:
        - path:
            type: PathPrefix
            value: /checkout
      backendRefs:
        - name: checkout
          port: 8080
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Namespace:  "prod",
				Name:       "checkout",
				HTTPRoute: &HTTPRoute{
					Hostnames:  []string{"shop.example.com"},
					ParentRefs: []ParentRef{{Name: "edge", SectionName: "https"}},
					Rules: []Rule{{
						Matches:     []Match{{Path: &PathMatch{Type: "PathPrefix", Value: "/checkout"}}},
						BackendRefs: []BackendRef{{Name: "checkout", Port: 8080}},
					}},
				},
			}},
		},
		{
			name: "single v1 gateway",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  namespace: prod
  name: edge
spec:
  gatewayClassName: envoy
  listeners:
    - name: https
      hostname: shop.example.com
      port: 443
      protocol: HTTPS
      tls:
        mode: Terminate
        certificateRefs:
          - kind: Secret
            name: shop-tls
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindGateway,
				Namespace:  "prod",
				Name:       "edge",
				Gateway: &Gateway{
					ClassName: "envoy",
					Listeners: []Listener{{
						Name:     "https",
						Hostname: "shop.example.com",
						Port:     443,
						Protocol: "HTTPS",
						TLS:      &TLS{Mode: "Terminate", CertificateRefs: []ObjectReference{{Kind: "Secret", Name: "shop-tls"}}},
					}},
				},
			}},
		},
		{
			name: "list kind with a gateway and an httproute",
			input: `
apiVersion: v1
kind: List
items:
  - apiVersion: gateway.networking.k8s.io/v1
    kind: Gateway
    metadata:
      name: edge
    spec:
      gatewayClassName: envoy
  - apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute
    metadata:
      name: status
    spec:
      parentRefs:
        - name: edge
      rules:
        - matches:
            - path:
                type: PathPrefix
                value: /status
          backendRefs:
            - name: status
              port: 80
`,
			want: []Resource{
				{
					APIVersion: APIVersion,
					Kind:       KindGateway,
					Name:       "edge",
					Gateway:    &Gateway{ClassName: "envoy"},
				},
				{
					APIVersion: APIVersion,
					Kind:       KindHTTPRoute,
					Name:       "status",
					HTTPRoute: &HTTPRoute{
						ParentRefs: []ParentRef{{Name: "edge"}},
						Rules: []Rule{{
							Matches:     []Match{{Path: &PathMatch{Type: "PathPrefix", Value: "/status"}}},
							BackendRefs: []BackendRef{{Name: "status", Port: 80}},
						}},
					},
				},
			},
		},
		{
			name: "multi document stream with empty documents",
			input: `---
# comment only document
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: web
spec:
  rules:
    - matches:
        - path:
            type: PathPrefix
            value: /
      backendRefs:
        - name: web
          port: 80
---
null
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Name:       "web",
				HTTPRoute: &HTTPRoute{
					Rules: []Rule{{
						Matches:     []Match{{Path: &PathMatch{Type: "PathPrefix", Value: "/"}}},
						BackendRefs: []BackendRef{{Name: "web", Port: 80}},
					}},
				},
			}},
		},
		{
			name:  "json document",
			input: `{"apiVersion":"gateway.networking.k8s.io/v1","kind":"HTTPRoute","metadata":{"namespace":"j","name":"json"},"spec":{"hostnames":["json.example.com"],"rules":[{"matches":[{"path":{"type":"Exact","value":"/j"}}],"backendRefs":[{"name":"json","port":80}]}]}}`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Namespace:  "j",
				Name:       "json",
				HTTPRoute: &HTTPRoute{
					Hostnames: []string{"json.example.com"},
					Rules: []Rule{{
						Matches:     []Match{{Path: &PathMatch{Type: "Exact", Value: "/j"}}},
						BackendRefs: []BackendRef{{Name: "json", Port: 80}},
					}},
				},
			}},
		},
		{
			name:  "empty input",
			input: "",
			want:  nil,
		},
		{
			name: "v1beta1 httproute is rejected",
			input: `
apiVersion: gateway.networking.k8s.io/v1beta1
kind: HTTPRoute
metadata:
  name: beta
`,
			wantErr:    true,
			wantCode:   diag.CodePlanManifest,
			wantErrSub: "gateway.networking.k8s.io/v1beta1",
		},
		{
			name: "v1beta1 gateway is rejected",
			input: `
apiVersion: gateway.networking.k8s.io/v1beta1
kind: Gateway
metadata:
  name: beta
`,
			wantErr:    true,
			wantCode:   diag.CodePlanManifest,
			wantErrSub: "gateway.networking.k8s.io/v1beta1",
		},
		{
			name: "v1alpha2 httproute is rejected",
			input: `
apiVersion: gateway.networking.k8s.io/v1alpha2
kind: HTTPRoute
metadata:
  name: alpha
`,
			wantErr:    true,
			wantCode:   diag.CodePlanManifest,
			wantErrSub: "gateway.networking.k8s.io/v1alpha2",
		},
		{
			name: "config map kind is skipped",
			input: `
apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
`,
			wantSkipped: []Skipped{{Kind: "ConfigMap", Name: "settings"}},
		},
		{
			name: "grpc route kind is skipped",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: GRPCRoute
metadata:
  namespace: prod
  name: grpc
`,
			wantSkipped: []Skipped{{Kind: "GRPCRoute", Namespace: "prod", Name: "grpc"}},
		},
		{
			name: "list item of another kind is skipped",
			input: `
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Service
    metadata:
      name: checkout
`,
			wantSkipped: []Skipped{{Kind: "Service", Name: "checkout"}},
		},
		{
			name: "document without a kind is skipped",
			input: `
apiVersion: gateway.networking.k8s.io/v1
metadata:
  name: kindless
`,
			wantSkipped: []Skipped{{Kind: "", Name: "kindless"}},
		},
		{
			name: "ingress document is skipped silently",
			input: `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  namespace: prod
  name: web
`,
			want:        nil,
			wantSkipped: nil,
		},
		{
			name: "unsupported kind without metadata is skipped",
			input: `
apiVersion: v1
kind: Secret
`,
			wantSkipped: []Skipped{{Kind: "Secret"}},
		},
		{
			name: "sequence document is rejected",
			input: `
- apiVersion: gateway.networking.k8s.io/v1
`,
			wantErr:    true,
			wantCode:   diag.CodePlanManifest,
			wantErrSub: "not a Kubernetes object",
		},
		{
			name: "malformed yaml is rejected",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: [unterminated
`,
			wantErr:    true,
			wantCode:   diag.CodePlanManifest,
			wantErrSub: "VAR-PLAN-0003",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, skipped, err := Parse(strings.NewReader(test.input))
			if test.wantErr {
				assertDiagnostic(t, err, test.wantCode, test.wantErrSub)
				return
			}
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Parse() resources = %#v, want %#v", got, test.want)
			}
			if !reflect.DeepEqual(skipped, test.wantSkipped) {
				t.Fatalf("Parse() skipped = %#v, want %#v", skipped, test.wantSkipped)
			}
		})
	}
}

// TestParseEdges covers the optional fields of the v1 shapes: a route or
// gateway without a spec, matches without a path, every filter payload and a
// listener without TLS. Source: the Gateway API v1 specification
// (https://gateway-api.sigs.k8s.io/reference/spec/). VERIFY: written from the
// spec, not captured from real ingress2gateway output.
func TestParseEdges(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []Resource
	}{
		{
			name: "httproute without a spec",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: empty
`,
			want: []Resource{{APIVersion: APIVersion, Kind: KindHTTPRoute, Name: "empty", HTTPRoute: &HTTPRoute{}}},
		},
		{
			name: "rule without matches or backends",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: bare
spec:
  rules:
    - {}
`,
			want: []Resource{{APIVersion: APIVersion, Kind: KindHTTPRoute, Name: "bare", HTTPRoute: &HTTPRoute{Rules: []Rule{{}}}}},
		},
		{
			name: "match with headers, query params and method but no path",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: headers
spec:
  rules:
    - matches:
        - headers:
            - type: Exact
              name: x-canary
              value: "true"
          queryParams:
            - type: Exact
              name: session
              value: sticky
          method: POST
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Name:       "headers",
				HTTPRoute: &HTTPRoute{Rules: []Rule{{Matches: []Match{{
					Headers:     []HeaderMatch{{Type: "Exact", Name: "x-canary", Value: "true"}},
					QueryParams: []QueryParamMatch{{Type: "Exact", Name: "session", Value: "sticky"}},
					Method:      "POST",
				}}}}},
			}},
		},
		{
			name: "parent ref and backend ref with group, kind, namespace and port",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: cross
spec:
  parentRefs:
    - group: gateway.networking.k8s.io
      kind: Gateway
      namespace: infra
      name: edge
      sectionName: http
      port: 80
  rules:
    - backendRefs:
        - group: multicluster.x-k8s.io
          kind: ServiceImport
          namespace: backends
          name: checkout
          port: 8080
          weight: 5
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Name:       "cross",
				HTTPRoute: &HTTPRoute{
					ParentRefs: []ParentRef{{Group: "gateway.networking.k8s.io", Kind: "Gateway", Namespace: "infra", Name: "edge", SectionName: "http", Port: 80}},
					Rules: []Rule{{BackendRefs: []BackendRef{{
						Group: "multicluster.x-k8s.io", Kind: "ServiceImport", Namespace: "backends", Name: "checkout", Port: 8080, Weight: intPtr(5),
					}}}},
				},
			}},
		},
		{
			name: "response header modifier, mirror and extension ref filters",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: filters
spec:
  rules:
    - filters:
        - type: ResponseHeaderModifier
          responseHeaderModifier:
            set:
              - name: strict-transport-security
                value: max-age=31536000
            add:
              - name: x-varco
                value: "1"
            remove:
              - server
        - type: RequestMirror
          requestMirror:
            backendRef:
              name: shadow
              port: 8080
        - type: ExtensionRef
          extensionRef:
            group: example.com
            kind: Policy
            name: custom
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Name:       "filters",
				HTTPRoute: &HTTPRoute{Rules: []Rule{{Filters: []Filter{
					{
						Type: "ResponseHeaderModifier",
						ResponseHeaderModifier: &HeaderModifier{
							Set:    []Header{{Name: "strict-transport-security", Value: "max-age=31536000"}},
							Add:    []Header{{Name: "x-varco", Value: "1"}},
							Remove: []string{"server"},
						},
					},
					{Type: "RequestMirror", RequestMirror: &BackendRef{Name: "shadow", Port: 8080}},
					{Type: "ExtensionRef", ExtensionRef: &ObjectReference{Group: "example.com", Kind: "Policy", Name: "custom"}},
				}}}},
			}},
		},
		{
			name: "redirect and rewrite without a path modifier",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: minimal-filters
spec:
  rules:
    - filters:
        - type: RequestRedirect
          requestRedirect:
            scheme: https
            statusCode: 302
        - type: URLRewrite
          urlRewrite:
            hostname: internal.example.com
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindHTTPRoute,
				Name:       "minimal-filters",
				HTTPRoute: &HTTPRoute{Rules: []Rule{{Filters: []Filter{
					{Type: "RequestRedirect", RequestRedirect: &RequestRedirect{Scheme: "https", StatusCode: 302}},
					{Type: "URLRewrite", URLRewrite: &URLRewrite{Hostname: "internal.example.com"}},
				}}}},
			}},
		},
		{
			name: "gateway without listeners",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: bare
spec:
  gatewayClassName: envoy
`,
			want: []Resource{{APIVersion: APIVersion, Kind: KindGateway, Name: "bare", Gateway: &Gateway{ClassName: "envoy"}}},
		},
		{
			name: "listener without tls and tls without certificate refs",
			input: `
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: listeners
spec:
  gatewayClassName: envoy
  listeners:
    - name: http
      port: 80
      protocol: HTTP
    - name: passthrough
      port: 443
      protocol: TLS
      tls:
        mode: Passthrough
`,
			want: []Resource{{
				APIVersion: APIVersion,
				Kind:       KindGateway,
				Name:       "listeners",
				Gateway: &Gateway{ClassName: "envoy", Listeners: []Listener{
					{Name: "http", Port: 80, Protocol: "HTTP"},
					{Name: "passthrough", Port: 443, Protocol: "TLS", TLS: &TLS{Mode: "Passthrough"}},
				}},
			}},
		},
		{
			name: "list holding a nested list",
			input: `
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: List
    items:
      - apiVersion: gateway.networking.k8s.io/v1
        kind: HTTPRoute
        metadata:
          name: nested
  - apiVersion: gateway.networking.k8s.io/v1
    kind: Gateway
    metadata:
      name: sibling
`,
			want: []Resource{
				{APIVersion: APIVersion, Kind: KindHTTPRoute, Name: "nested", HTTPRoute: &HTTPRoute{}},
				{APIVersion: APIVersion, Kind: KindGateway, Name: "sibling", Gateway: &Gateway{}},
			},
		},
		{
			name: "list without items",
			input: `
apiVersion: v1
kind: List
`,
			want: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, skipped, err := Parse(strings.NewReader(test.input))
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Parse() = %#v, want %#v", got, test.want)
			}
			if len(skipped) != 0 {
				t.Fatalf("Parse() skipped = %#v, want none", skipped)
			}
		})
	}
}

// assertDiagnostic checks that err carries the diagnostic code and message
// substring. Sources: internal/gateway/gateway.go (every manifest failure
// carries a diagnostic) and docs/dev/add-diagnostic.md.
func assertDiagnostic(t *testing.T, err error, code diag.Code, sub string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Parse() error = nil, want %s", code)
	}
	if !strings.Contains(err.Error(), sub) {
		t.Fatalf("Parse() error = %q, want substring %q", err, sub)
	}
	var diagnostic *diag.Error
	if !errors.As(err, &diagnostic) {
		t.Fatalf("Parse() error %v does not carry a diagnostic", err)
	}
	if diagnostic.Diagnostic.Code != code {
		t.Fatalf("diagnostic code = %s, want %s", diagnostic.Diagnostic.Code, code)
	}
}

func intPtr(value int) *int { return &value }

// TestManifestErrorsPutTheCodeFirst mirrors the Ingress parser contract: every
// manifest failure names the diagnostic code first and the document after it.
// Source: internal/gateway/gateway.go documentError.
func TestManifestErrorsPutTheCodeFirst(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		prefix string
	}{
		{
			name:   "yaml decode error",
			input:  "apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n\tname: tab\n",
			prefix: "VAR-PLAN-0003: document 1: ",
		},
		{
			name:   "unsupported api version",
			input:  "apiVersion: gateway.networking.k8s.io/v1beta1\nkind: HTTPRoute\nmetadata:\n  name: beta\n",
			prefix: "VAR-PLAN-0003: document 1: ",
		},
		{
			name:   "document is not a kubernetes object",
			input:  "- apiVersion: gateway.networking.k8s.io/v1\n",
			prefix: "VAR-PLAN-0003: document 1: ",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := Parse(strings.NewReader(test.input))
			if err == nil {
				t.Fatal("Parse() error = nil, want a manifest error")
			}
			if !strings.HasPrefix(err.Error(), test.prefix) {
				t.Fatalf("Parse() error = %q, want prefix %q", err, test.prefix)
			}
			var diagnostic *diag.Error
			if !errors.As(err, &diagnostic) {
				t.Fatalf("Parse() error %v does not carry a diagnostic", err)
			}
			if !strings.HasPrefix(diagnostic.Diagnostic.Message, "document 1: ") {
				t.Fatalf("diagnostic message = %q, want the document first", diagnostic.Diagnostic.Message)
			}
		})
	}
}

// TestParseLimits checks the Ingress-equivalent limits: 8 MiB of input, 64
// levels of nesting and 100000 YAML nodes. Source: docs/adr/0010-input-limits-
// and-plan-validation.md and internal/ingress/ingress.go ValidateDocument.
func TestParseLimits(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		message string
	}{
		{
			name:    "deep flow sequence",
			input:   strings.Repeat("[", 10000) + "0" + strings.Repeat("]", 10000),
			message: "maximum depth of 64",
		},
		{
			name:    "many nodes",
			input:   "[" + strings.Repeat("0,", 100000) + "0]",
			message: "100000-node limit",
		},
		{
			name:    "oversized input",
			input:   "#" + strings.Repeat("a", MaxInputBytes),
			message: "8388608-byte limit",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := Parse(strings.NewReader(test.input))
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("Parse() error = %v, want message containing %q", err, test.message)
			}
			assertDiagnostic(t, err, diag.CodePlanManifest, test.message)
		})
	}
}

// deepManifest returns a Gateway API manifest whose deepest YAML node sits at
// depth 64 when levels is 60, the same shape the Ingress boundary tests use.
// Source: internal/ingress/ingress.go ValidateDocument (the depth limit is 64).
func deepManifest(levels int) string {
	var builder strings.Builder
	builder.WriteString("apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: deep\nx-padding:\n")
	indent := "  "
	for index := 0; index < levels; index++ {
		builder.WriteString(indent + "k:\n")
		indent += "  "
	}
	builder.WriteString(indent + "leaf: 1\n")
	return builder.String()
}

// nodeManifest returns a Gateway API manifest with exactly 12+elements YAML
// nodes, the same shape the Ingress boundary tests use. Source:
// internal/ingress/ingress.go ValidateDocument (the node limit is 100000).
func nodeManifest(elements int) string {
	var builder strings.Builder
	builder.WriteString("apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: nodes\nx-pad: [")
	for index := 0; index < elements; index++ {
		if index > 0 {
			builder.WriteString(",")
		}
		builder.WriteString("0")
	}
	builder.WriteString("]\n")
	return builder.String()
}

// TestParseLimitEdges covers the shared limits at their exact boundary.
// Source: internal/ingress/ingress.go ValidateDocument and MaxInputBytes.
func TestParseLimitEdges(t *testing.T) {
	t.Run("exactly the depth limit", func(t *testing.T) {
		got, _, err := Parse(strings.NewReader(deepManifest(60)))
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got) != 1 || got[0].Name != "deep" {
			t.Fatalf("resources = %#v, want one HTTPRoute named deep", got)
		}
	})
	t.Run("one level over the depth limit", func(t *testing.T) {
		_, _, err := Parse(strings.NewReader(deepManifest(61)))
		assertDiagnostic(t, err, diag.CodePlanManifest, "YAML document nesting exceeds the maximum depth of 64")
	})
	t.Run("exactly the node limit", func(t *testing.T) {
		got, _, err := Parse(strings.NewReader(nodeManifest(99988)))
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got) != 1 || got[0].Name != "nodes" {
			t.Fatalf("resources = %#v, want one HTTPRoute named nodes", got)
		}
	})
	t.Run("one node over the limit", func(t *testing.T) {
		_, _, err := Parse(strings.NewReader(nodeManifest(99989)))
		assertDiagnostic(t, err, diag.CodePlanManifest, "YAML document exceeds the 100000-node limit")
	})
	t.Run("exactly the size limit", func(t *testing.T) {
		content := "#" + strings.Repeat("a", MaxInputBytes-1)
		got, _, err := Parse(strings.NewReader(content))
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("resources = %#v, want none", got)
		}
	})
	t.Run("one byte over the size limit", func(t *testing.T) {
		content := "#" + strings.Repeat("a", MaxInputBytes)
		_, _, err := Parse(strings.NewReader(content))
		assertDiagnostic(t, err, diag.CodePlanManifest, "manifest input exceeds the 8388608-byte limit")
	})
}

func TestResourceKey(t *testing.T) {
	if got := (Resource{Name: "edge"}).Key(); got != "edge" {
		t.Fatalf("Key() = %q, want edge", got)
	}
	if got := (Resource{Namespace: "prod", Name: "edge"}).Key(); got != "prod/edge" {
		t.Fatalf("Key() = %q, want prod/edge", got)
	}
}

// TestParseIsDeterministic guards the convention that the same manifest always
// yields the same resources, in the same order.
func TestParseIsDeterministic(t *testing.T) {
	input := `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: one
spec:
  hostnames:
    - one.example.com
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: two
`
	first, firstSkipped, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	second, secondSkipped, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(firstSkipped, secondSkipped) {
		t.Fatalf("Parse() is not deterministic: %#v/%#v vs %#v/%#v", first, firstSkipped, second, secondSkipped)
	}
}

// TestParseSkippedOrder checks that skipped documents are reported in document
// order, across a stream and inside a List, while Ingress documents stay silent.
// Source: docs/adr/0015-gateway-api-plan-input.md (unsupported constructs surface
// as VAR-PLAN-0012 warnings) and internal/ingress/ingress.go (other kinds ignored).
func TestParseSkippedOrder(t *testing.T) {
	input := `
apiVersion: v1
kind: Service
metadata:
  namespace: prod
  name: checkout
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: owned-by-ingress
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: web
---
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: settings
  - apiVersion: gateway.networking.k8s.io/v1
    kind: GRPCRoute
    metadata:
      namespace: prod
      name: grpc
  - apiVersion: networking.k8s.io/v1
    kind: Ingress
    metadata:
      name: nested-ingress
`
	resources, skipped, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(resources) != 1 || resources[0].Name != "web" {
		t.Fatalf("resources = %#v, want one HTTPRoute named web", resources)
	}
	want := []Skipped{
		{Kind: "Service", Namespace: "prod", Name: "checkout"},
		{Kind: "ConfigMap", Name: "settings"},
		{Kind: "GRPCRoute", Namespace: "prod", Name: "grpc"},
	}
	if !reflect.DeepEqual(skipped, want) {
		t.Fatalf("skipped = %#v, want %#v", skipped, want)
	}
}

// TestParseSkippedKindIsBounded checks that a huge kind from untrusted input is
// capped in the reported value. Source: internal/gateway/gateway.go boundSkipped.
func TestParseSkippedKindIsBounded(t *testing.T) {
	huge := strings.Repeat("K", maxSkippedKindLength+100)
	input := "apiVersion: v1\nkind: " + huge + "\nmetadata:\n  name: big\n"
	_, skipped, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(skipped) != 1 {
		t.Fatalf("skipped = %#v, want one entry", skipped)
	}
	if len(skipped[0].Kind) != maxSkippedKindLength {
		t.Fatalf("kind length = %d, want %d", len(skipped[0].Kind), maxSkippedKindLength)
	}
	if skipped[0].Name != "big" {
		t.Fatalf("name = %q, want big", skipped[0].Name)
	}
}

// TestParseSkippedIdentityIsBounded checks that the namespace and name echoed
// for a skipped document are capped like the kind, and that control characters
// are dropped from all three. Source: internal/gateway/gateway.go boundSkipped.
func TestParseSkippedIdentityIsBounded(t *testing.T) {
	input := "apiVersion: v1\nkind: \"Bad\\x01Kind\"\nmetadata:\n  namespace: \"ns\\x02" + strings.Repeat("n", 300) + "\"\n  name: \"na\\x03me\"\n"
	_, skipped, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	want := Skipped{Kind: "BadKind", Namespace: "ns" + strings.Repeat("n", 250), Name: "name"}
	if len(skipped) != 1 || !reflect.DeepEqual(skipped[0], want) {
		t.Fatalf("skipped = %#v, want %#v", skipped, want)
	}
}

// TestParseBackendRefFilters checks that filters declared on a backendRef are
// captured per backend instead of being dropped. Source: the Gateway API v1
// specification (HTTPBackendRef.filters,
// https://gateway-api.sigs.k8s.io/reference/spec/).
func TestParseBackendRefFilters(t *testing.T) {
	input := `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: backend-filters
spec:
  rules:
    - backendRefs:
        - name: checkout
          port: 8080
          filters:
            - type: RequestHeaderModifier
              requestHeaderModifier:
                set:
                  - name: x-backend
                    value: checkout
        - name: canary
          port: 8080
`
	got, _, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got) != 1 || got[0].HTTPRoute == nil || len(got[0].HTTPRoute.Rules) != 1 {
		t.Fatalf("Parse() = %#v, want one HTTPRoute with one rule", got)
	}
	want := []BackendRef{
		{Name: "checkout", Port: 8080, Filters: []Filter{{
			Type:                  "RequestHeaderModifier",
			RequestHeaderModifier: &HeaderModifier{Set: []Header{{Name: "x-backend", Value: "checkout"}}},
		}}},
		{Name: "canary", Port: 8080},
	}
	if !reflect.DeepEqual(got[0].HTTPRoute.Rules[0].BackendRefs, want) {
		t.Fatalf("backendRefs = %#v, want %#v", got[0].HTTPRoute.Rules[0].BackendRefs, want)
	}
}

// TestParseBackendRefWeight checks that an explicit weight of 0 is kept apart
// from an unset weight, in the model and in its JSON rendering. Source: the
// Gateway API v1 specification (HTTPBackendRef.weight,
// https://gateway-api.sigs.k8s.io/reference/spec/).
func TestParseBackendRefWeight(t *testing.T) {
	input := `
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: weights
spec:
  rules:
    - backendRefs:
        - name: zero
          port: 80
          weight: 0
        - name: unset
          port: 80
`
	got, _, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got) != 1 || got[0].HTTPRoute == nil || len(got[0].HTTPRoute.Rules) != 1 {
		t.Fatalf("Parse() = %#v, want one HTTPRoute with one rule", got)
	}
	refs := got[0].HTTPRoute.Rules[0].BackendRefs
	if len(refs) != 2 {
		t.Fatalf("backendRefs = %#v, want two", refs)
	}
	if refs[0].Weight == nil || *refs[0].Weight != 0 {
		t.Fatalf("explicit weight = %#v, want a pointer to 0", refs[0].Weight)
	}
	if refs[1].Weight != nil {
		t.Fatalf("unset weight = %#v, want nil", refs[1].Weight)
	}
	explicit, err := json.Marshal(refs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(explicit), `"weight":0`) {
		t.Fatalf("explicit weight JSON = %s, want weight 0 rendered", explicit)
	}
	unset, err := json.Marshal(refs[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(unset), "weight") {
		t.Fatalf("unset weight JSON = %s, want weight omitted", unset)
	}
}

// TestParseListItemsMustBeExplicit checks that a List whose items arrive
// through a YAML merge key is refused instead of parsing to nothing, that a
// List with two items keys is refused, and that merge keys elsewhere keep
// working. Sources: the YAML 1.2 specification (merge keys) and
// internal/gateway/gateway.go parseList.
func TestParseListItemsMustBeExplicit(t *testing.T) {
	t.Run("items from a merge key are rejected", func(t *testing.T) {
		input := `
defaults: &defaults
  items:
    - apiVersion: gateway.networking.k8s.io/v1
      kind: HTTPRoute
      metadata:
        name: merged
apiVersion: v1
kind: List
<<: *defaults
`
		_, _, err := Parse(strings.NewReader(input))
		assertDiagnostic(t, err, diag.CodePlanManifest, "merge key")
	})
	t.Run("duplicate items keys are rejected", func(t *testing.T) {
		input := `
apiVersion: v1
kind: List
items:
  - apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute
    metadata:
      name: first
items:
  - apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute
    metadata:
      name: second
`
		_, _, err := Parse(strings.NewReader(input))
		assertDiagnostic(t, err, diag.CodePlanManifest, `mapping key "items" already defined`)
	})
	t.Run("explicit items beside a merge key still parse", func(t *testing.T) {
		input := `
extra: &extra
  metadata:
    name: ignored
apiVersion: v1
kind: List
<<: *extra
items:
  - apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute
    metadata:
      name: explicit
`
		got, _, err := Parse(strings.NewReader(input))
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got) != 1 || got[0].Name != "explicit" {
			t.Fatalf("Parse() = %#v, want one HTTPRoute named explicit", got)
		}
	})
	t.Run("merge keys outside a List still parse", func(t *testing.T) {
		input := `
defaults: &defaults
  namespace: prod
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  <<: *defaults
  name: merged
`
		got, _, err := Parse(strings.NewReader(input))
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got) != 1 || got[0].Key() != "prod/merged" {
			t.Fatalf("Parse() = %#v, want one HTTPRoute prod/merged", got)
		}
	})
}

func TestSkippedKey(t *testing.T) {
	if got := (Skipped{Kind: "Service", Name: "checkout"}).Key(); got != "checkout" {
		t.Fatalf("Key() = %q, want checkout", got)
	}
	if got := (Skipped{Kind: "Service", Namespace: "prod", Name: "checkout"}).Key(); got != "prod/checkout" {
		t.Fatalf("Key() = %q, want prod/checkout", got)
	}
	if got := (Skipped{Kind: "Service"}).Key(); got != "" {
		t.Fatalf("Key() = %q, want empty", got)
	}
}

// TestUnsupportedKindIsAWarning checks the registry severity the skipped
// documents map to. Source: internal/diag/diag.go and docs/adr/0015.
func TestUnsupportedKindIsAWarning(t *testing.T) {
	diagnostic, err := diag.New(diag.CodePlanUnsupportedKind, "unsupported manifest kind")
	if err != nil {
		t.Fatal(err)
	}
	if diagnostic.Severity != diag.SeverityWarning {
		t.Fatalf("severity = %s, want warning", diagnostic.Severity)
	}
}
