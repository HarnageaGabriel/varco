package plan_test

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/gateway"
	"github.com/HarnageaGabriel/varco/internal/ingress"
	"github.com/HarnageaGabriel/varco/internal/plan"
)

// The Gateway API planning behaviors exercised here come from ADR 0015
// (docs/adr/0015-gateway-api-plan-input.md) and the Gateway API v1
// specification (https://gateway-api.sigs.k8s.io/reference/spec/).

func routeResource(name string, route *gateway.HTTPRoute) gateway.Resource {
	return gateway.Resource{
		APIVersion: gateway.APIVersion,
		Kind:       gateway.KindHTTPRoute,
		Namespace:  "ns",
		Name:       name,
		HTTPRoute:  route,
	}
}

func gatewayResource(name string, listeners ...gateway.Listener) gateway.Resource {
	return gateway.Resource{
		APIVersion: gateway.APIVersion,
		Kind:       gateway.KindGateway,
		Namespace:  "ns",
		Name:       name,
		Gateway:    &gateway.Gateway{ClassName: "envoy", Listeners: listeners},
	}
}

func httpListener(name string) gateway.Listener {
	return gateway.Listener{Name: name, Port: 80, Protocol: "HTTP"}
}

func httpsListener(name, hostname string) gateway.Listener {
	return gateway.Listener{
		Name: name, Hostname: hostname, Port: 443, Protocol: "HTTPS",
		TLS: &gateway.TLS{Mode: "Terminate"},
	}
}

func pathMatch(kind, value string) gateway.Match {
	return gateway.Match{Path: &gateway.PathMatch{Type: kind, Value: value}}
}

func singleMatchRoute(hostname string, match gateway.Match) *gateway.HTTPRoute {
	return &gateway.HTTPRoute{
		Hostnames: []string{hostname},
		Rules:     []gateway.Rule{{Matches: []gateway.Match{match}}},
	}
}

// routeCases returns the cases derived from an HTTPRoute, without the
// plan-wide synthetic families.
func routeCases(result plan.Plan) []plan.Case {
	var kept []plan.Case
	for _, item := range result.Cases {
		if strings.HasPrefix(item.Source.Ingress, "HTTPRoute ") {
			kept = append(kept, item)
		}
	}
	return kept
}

func familySet(cases []plan.Case) map[string]bool {
	families := make(map[string]bool)
	for _, item := range cases {
		families[item.Family] = true
	}
	return families
}

func hasFinding(result plan.Plan, code diag.Code) bool {
	for _, finding := range result.Unsupported {
		if finding.Code == code {
			return true
		}
	}
	return false
}

func hasWarning(result plan.Plan, code diag.Code) bool {
	for _, warning := range result.Warnings {
		if warning.Code == code {
			return true
		}
	}
	return false
}

// TestGatewayPathFamilies covers the per-field table of ADR 0015: PathPrefix
// gets the Ingress Prefix families, Exact gets no subpath or prefix-boundary,
// and a RegularExpression match is sampled. Gateway API matching is
// case-sensitive, so no family set ever contains case-flip.
func TestGatewayPathFamilies(t *testing.T) {
	tests := []struct {
		name     string
		match    gateway.Match
		basePath string
		families []string
	}{
		{
			name:     "PathPrefix",
			match:    pathMatch("PathPrefix", "/api"),
			basePath: "/api",
			families: []string{"base", "trailing-slash", "subpath", "prefix-boundary", "dot-segments", "double-slash"},
		},
		{
			name:     "Exact",
			match:    pathMatch("Exact", "/api"),
			basePath: "/api",
			families: []string{"base", "trailing-slash", "dot-segments", "double-slash"},
		},
		{
			name:     "RegularExpression sampled",
			match:    pathMatch("RegularExpression", "/old(/|$)(.*)"),
			basePath: "/old/varco-probe",
			families: []string{"base", "dot-segments", "double-slash"},
		},
		{
			name:     "RegularExpression captured ingress2gateway capture group",
			match:    pathMatch("RegularExpression", "(?i)/api/v1/items(/|$)(.*).*"),
			basePath: "/api/v1/items/varco-probe",
			families: []string{"base", "dot-segments", "double-slash"},
		},
		{
			name:     "RegularExpression captured ingress2gateway trailing wildcard",
			match:    pathMatch("RegularExpression", "(?i)/health.*"),
			basePath: "/health",
			families: []string{"base", "dot-segments", "double-slash"},
		},
		{
			name:     "RegularExpression captured ingress2gateway anchored trailing wildcard",
			match:    pathMatch("RegularExpression", "(?i)^/legacy.*"),
			basePath: "/legacy",
			families: []string{"base", "dot-segments", "double-slash"},
		},
		{
			name:     "RegularExpression captured ingress2gateway plain trailing wildcard",
			match:    pathMatch("RegularExpression", "(?i)/cart.*"),
			basePath: "/cart",
			families: []string{"base", "dot-segments", "double-slash"},
		},
		{
			name:     "RegularExpression captured ingress2gateway catalog",
			match:    pathMatch("RegularExpression", "(?i)/catalog(/|$)(.*).*"),
			basePath: "/catalog/varco-probe",
			families: []string{"base", "dot-segments", "double-slash"},
		},
		{
			name:     "PathPrefix root",
			match:    pathMatch("PathPrefix", "/"),
			basePath: "/",
			families: []string{"base", "subpath", "dot-segments", "double-slash"},
		},
		{
			name:     "omitted path match",
			match:    gateway.Match{},
			basePath: "/",
			families: []string{"base", "subpath", "dot-segments", "double-slash"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := singleMatchRoute("app.example.com", test.match)
			result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
			cases := routeCases(result)
			if len(cases) == 0 {
				t.Fatalf("no route cases planned; findings: %#v", result.Unsupported)
			}
			want := make(map[string]bool)
			for _, family := range test.families {
				want[family] = true
			}
			if got := familySet(cases); !reflect.DeepEqual(got, want) {
				t.Fatalf("families = %v, want %v", got, want)
			}
			for _, item := range cases {
				if item.Source.Ingress != "HTTPRoute ns/route" || item.Source.Rule != 0 || item.Source.Path != 0 {
					t.Fatalf("source = %#v, want HTTPRoute ns/route rule 0 path 0", item.Source)
				}
				if item.Family == plan.FamilyBase && item.Path != test.basePath {
					t.Fatalf("base path = %q, want %q", item.Path, test.basePath)
				}
				if item.Scheme != plan.SchemeHTTP || item.Method != plan.MethodGet {
					t.Fatalf("case = %#v, want plain HTTP GET", item)
				}
			}
		})
	}
}

// TestGatewayUnsupportedMatchFields covers the v1 limits of ADR 0015: a method
// other than GET, header matches, query matches and unknown path types are
// VAR-PLAN-0012 findings, and an unsupported match never blocks its siblings.
func TestGatewayUnsupportedMatchFields(t *testing.T) {
	tests := []struct {
		name  string
		match gateway.Match
	}{
		{
			name:  "POST method",
			match: gateway.Match{Path: &gateway.PathMatch{Type: "Exact", Value: "/post"}, Method: "POST"},
		},
		{
			name: "header match",
			match: gateway.Match{
				Path:    &gateway.PathMatch{Type: "Exact", Value: "/headers"},
				Headers: []gateway.HeaderMatch{{Name: "x-canary", Value: "true"}},
			},
		},
		{
			name: "query match",
			match: gateway.Match{
				Path:        &gateway.PathMatch{Type: "Exact", Value: "/query"},
				QueryParams: []gateway.QueryParamMatch{{Name: "session", Value: "sticky"}},
			},
		},
		{
			name:  "unknown path type",
			match: pathMatch("Unknown", "/unknown"),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := &gateway.HTTPRoute{
				Hostnames: []string{"app.example.com"},
				Rules: []gateway.Rule{{Matches: []gateway.Match{
					test.match,
					pathMatch("Exact", "/ok"),
				}}},
			}
			result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
			if !hasFinding(result, diag.CodePlanUnsupportedKind) {
				t.Fatalf("no VAR-PLAN-0012 finding; findings: %#v", result.Unsupported)
			}
			cases := routeCases(result)
			if len(cases) == 0 {
				t.Fatal("the supported sibling match was not planned")
			}
			for _, item := range cases {
				if item.Source.Path != 1 {
					t.Fatalf("case from the unsupported match: %#v", item)
				}
			}
		})
	}
}

// TestGatewayRegexUnsampleable covers VAR-PLAN-0002: a RegularExpression match
// varco cannot reduce to one literal path is reported, never guessed.
func TestGatewayRegexUnsampleable(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("RegularExpression", "/x[abc"))
	result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
	if !hasFinding(result, diag.CodePlanRegexSample) {
		t.Fatalf("no VAR-PLAN-0002 finding; findings: %#v", result.Unsupported)
	}
	if cases := routeCases(result); len(cases) != 0 {
		t.Fatalf("unsampleable regex planned cases: %#v", cases)
	}
}

// TestGatewayFilters covers the filter rows of the ADR 0015 table:
// RequestRedirect adds a note to the base GET, URLRewrite adds base plus
// subpath plus a note, CORS plans every family like a rule without it and is
// noted, and every other rule or backend filter is a VAR-PLAN-0012 finding
// that skips the whole rule.
func TestGatewayFilters(t *testing.T) {
	redirect := gateway.Filter{Type: "RequestRedirect", RequestRedirect: &gateway.RequestRedirect{StatusCode: 301}}
	rewrite := gateway.Filter{Type: "URLRewrite", URLRewrite: &gateway.URLRewrite{Path: &gateway.PathModifier{Type: "ReplacePrefixMatch", Value: "/v2"}}}
	modifier := gateway.Filter{Type: "RequestHeaderModifier", RequestHeaderModifier: &gateway.HeaderModifier{Remove: []string{"x-debug"}}}
	cors := gateway.Filter{Type: "CORS"}
	plain := gateway.Rule{Matches: []gateway.Match{pathMatch("PathPrefix", "/promo")}}
	tests := []struct {
		name           string
		rule           gateway.Rule
		wantCases      bool
		wantSubpath    bool
		wantNote       string
		sameFamiliesAs *gateway.Rule
	}{
		{
			name:      "RequestRedirect notes the base GET",
			rule:      gateway.Rule{Matches: []gateway.Match{pathMatch("Exact", "/promo")}, Filters: []gateway.Filter{redirect}},
			wantCases: true,
			wantNote:  "requestRedirect",
		},
		{
			name:        "URLRewrite adds subpath and a note",
			rule:        gateway.Rule{Matches: []gateway.Match{pathMatch("Exact", "/promo")}, Filters: []gateway.Filter{rewrite}},
			wantCases:   true,
			wantSubpath: true,
			wantNote:    "urlRewrite",
		},
		{
			name:           "CORS plans the same families and notes response comparison",
			rule:           gateway.Rule{Matches: []gateway.Match{pathMatch("PathPrefix", "/promo")}, Filters: []gateway.Filter{cors}},
			wantCases:      true,
			wantSubpath:    true,
			wantNote:       "CORS response headers are compared by the probe, not derived from the filter",
			sameFamiliesAs: &plain,
		},
		{
			name:      "CORS with another unsupported filter is skipped",
			rule:      gateway.Rule{Matches: []gateway.Match{pathMatch("Exact", "/promo")}, Filters: []gateway.Filter{cors, modifier}},
			wantCases: false,
		},
		{
			name:      "RequestHeaderModifier is unsupported",
			rule:      gateway.Rule{Matches: []gateway.Match{pathMatch("Exact", "/promo")}, Filters: []gateway.Filter{modifier}},
			wantCases: false,
		},
		{
			name: "backend filter is unsupported",
			rule: gateway.Rule{
				Matches:     []gateway.Match{pathMatch("Exact", "/promo")},
				BackendRefs: []gateway.BackendRef{{Name: "app", Filters: []gateway.Filter{modifier}}},
			},
			wantCases: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := &gateway.HTTPRoute{Hostnames: []string{"app.example.com"}, Rules: []gateway.Rule{test.rule}}
			result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
			cases := routeCases(result)
			if test.wantCases {
				if len(cases) == 0 {
					t.Fatalf("no cases planned; findings: %#v", result.Unsupported)
				}
				if got := familySet(cases)[plan.FamilySubpath]; got != test.wantSubpath {
					t.Fatalf("subpath family = %v, want %v", got, test.wantSubpath)
				}
				if test.wantNote != "" {
					found := false
					for _, item := range cases {
						if strings.Contains(item.Note, test.wantNote) {
							found = true
						}
					}
					if !found {
						t.Fatalf("no case note contains %q", test.wantNote)
					}
				}
				if test.sameFamiliesAs != nil {
					other := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", &gateway.HTTPRoute{Hostnames: []string{"app.example.com"}, Rules: []gateway.Rule{*test.sameFamiliesAs}})}})
					got, want := familySet(cases), familySet(routeCases(other))
					if len(got) != len(want) {
						t.Fatalf("families = %v, want %v", got, want)
					}
					for family := range want {
						if !got[family] {
							t.Fatalf("families = %v, want %v", got, want)
						}
					}
				}
				return
			}
			if len(cases) != 0 {
				t.Fatalf("unsupported filter planned cases: %#v", cases)
			}
			if !hasFinding(result, diag.CodePlanUnsupportedKind) {
				t.Fatalf("no VAR-PLAN-0012 finding; findings: %#v", result.Unsupported)
			}
		})
	}
}

// TestGatewayBackendWeights covers the weight pointer semantics: an explicit 0
// on every backendRef means no traffic and is reported, while an absent weight
// (the default) or a positive weight still plans.
func TestGatewayBackendWeights(t *testing.T) {
	zero, one := 0, 1
	tests := []struct {
		name      string
		refs      []gateway.BackendRef
		wantCases bool
	}{
		{name: "absent weight plans", refs: []gateway.BackendRef{{Name: "app"}}, wantCases: true},
		{name: "positive weight plans", refs: []gateway.BackendRef{{Name: "app", Weight: &one}}, wantCases: true},
		{name: "mixed weights plan", refs: []gateway.BackendRef{{Name: "app", Weight: &one}, {Name: "canary", Weight: &zero}}, wantCases: true},
		{name: "all zero weights report", refs: []gateway.BackendRef{{Name: "app", Weight: &zero}, {Name: "canary", Weight: &zero}}, wantCases: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := &gateway.HTTPRoute{
				Hostnames: []string{"app.example.com"},
				Rules:     []gateway.Rule{{Matches: []gateway.Match{pathMatch("Exact", "/ok")}, BackendRefs: test.refs}},
			}
			result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
			cases := routeCases(result)
			if test.wantCases {
				if len(cases) == 0 {
					t.Fatalf("no cases planned; findings: %#v", result.Unsupported)
				}
				return
			}
			if len(cases) != 0 {
				t.Fatalf("zero-traffic rule planned cases: %#v", cases)
			}
			if !hasFinding(result, diag.CodePlanUnsupportedKind) {
				t.Fatalf("no VAR-PLAN-0012 finding; findings: %#v", result.Unsupported)
			}
		})
	}
}

// TestGatewayHostnames covers the hostname row of ADR 0015: a wildcard becomes
// varco-probe with VAR-PLAN-0004, an empty list falls back to the listener
// hostname, then --default-host, then VAR-PLAN-0005.
func TestGatewayHostnames(t *testing.T) {
	tests := []struct {
		name        string
		hostnames   []string
		listeners   []gateway.Listener
		defaultHost string
		wantHost    string
		wantCode    diag.Code
		wantWarning bool
	}{
		{
			name:        "wildcard hostname",
			hostnames:   []string{"*.example.com"},
			wantHost:    "varco-probe.example.com",
			wantCode:    diag.CodePlanWildcardHost,
			wantWarning: true,
		},
		{
			name:      "listener hostname fallback",
			listeners: []gateway.Listener{httpsListener("https", "shop.example.com")},
			wantHost:  "shop.example.com",
		},
		{
			name:        "default host fallback",
			defaultHost: "fallback.example.com",
			wantHost:    "fallback.example.com",
		},
		{
			name:     "no host at all",
			wantCode: diag.CodePlanRuleWithoutHost,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := &gateway.HTTPRoute{
				Hostnames:  test.hostnames,
				ParentRefs: []gateway.ParentRef{{Name: "edge"}},
				Rules:      []gateway.Rule{{Matches: []gateway.Match{pathMatch("PathPrefix", "/api")}}},
			}
			resources := []gateway.Resource{routeResource("route", route)}
			if test.listeners != nil {
				resources = append(resources, gatewayResource("edge", test.listeners...))
			}
			result := plan.Build(nil, plan.Options{GatewayResources: resources, DefaultHost: test.defaultHost})
			if test.wantHost == "" {
				if !hasFinding(result, test.wantCode) {
					t.Fatalf("no %s finding; findings: %#v", test.wantCode, result.Unsupported)
				}
				if cases := routeCases(result); len(cases) != 0 {
					t.Fatalf("hostless route planned cases: %#v", cases)
				}
				return
			}
			cases := routeCases(result)
			if len(cases) == 0 {
				t.Fatalf("no cases planned; findings: %#v", result.Unsupported)
			}
			for _, item := range cases {
				if item.Host != test.wantHost {
					t.Fatalf("host = %q, want %q", item.Host, test.wantHost)
				}
			}
			if test.wantWarning && !hasWarning(result, test.wantCode) {
				t.Fatalf("no %s warning; warnings: %#v", test.wantCode, result.Warnings)
			}
		})
	}
}

// TestGatewayListeners covers the Gateway row of ADR 0015: HTTP and HTTPS
// listeners with TLS Terminate set the scheme and SNI, the redirect comes only
// through parentRefs, and non-HTTP(S) listeners are VAR-PLAN-0012 findings.
func TestGatewayListeners(t *testing.T) {
	tests := []struct {
		name         string
		listeners    []gateway.Listener
		ref          gateway.ParentRef
		wantScheme   string
		wantRedirect bool
		wantFinding  bool
		wantWarning  bool
	}{
		{
			name:         "HTTPS Terminate",
			listeners:    []gateway.Listener{httpsListener("https", "app.example.com")},
			ref:          gateway.ParentRef{Name: "edge"},
			wantScheme:   plan.SchemeHTTPS,
			wantRedirect: true,
		},
		{
			name:       "HTTP listener",
			listeners:  []gateway.Listener{httpListener("http")},
			ref:        gateway.ParentRef{Name: "edge"},
			wantScheme: plan.SchemeHTTP,
		},
		{
			name:       "sectionName selects the HTTP listener",
			listeners:  []gateway.Listener{httpListener("http"), httpsListener("https", "app.example.com")},
			ref:        gateway.ParentRef{Name: "edge", SectionName: "http"},
			wantScheme: plan.SchemeHTTP,
		},
		{
			name:         "port selects the HTTPS listener",
			listeners:    []gateway.Listener{httpListener("http"), httpsListener("https", "app.example.com")},
			ref:          gateway.ParentRef{Name: "edge", Port: 443},
			wantScheme:   plan.SchemeHTTPS,
			wantRedirect: true,
		},
		{
			name:        "TCP listener is unsupported",
			listeners:   []gateway.Listener{{Name: "tcp", Port: 9000, Protocol: "TCP"}},
			ref:         gateway.ParentRef{Name: "edge"},
			wantFinding: true,
		},
		{
			name: "HTTPS Passthrough is unsupported",
			listeners: []gateway.Listener{{
				Name: "pass", Port: 443, Protocol: "HTTPS", TLS: &gateway.TLS{Mode: "Passthrough"},
			}},
			ref:         gateway.ParentRef{Name: "edge"},
			wantFinding: true,
		},
		{
			name:        "missing parent Gateway warns and plans HTTP",
			ref:         gateway.ParentRef{Name: "absent"},
			wantScheme:  plan.SchemeHTTP,
			wantWarning: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
			route.ParentRefs = []gateway.ParentRef{test.ref}
			resources := []gateway.Resource{routeResource("route", route)}
			if test.listeners != nil {
				resources = append(resources, gatewayResource("edge", test.listeners...))
			}
			result := plan.Build(nil, plan.Options{GatewayResources: resources})
			if test.wantFinding {
				if !hasFinding(result, diag.CodePlanUnsupportedKind) {
					t.Fatalf("no VAR-PLAN-0012 finding; findings: %#v", result.Unsupported)
				}
				if cases := routeCases(result); len(cases) != 0 {
					t.Fatalf("unsupported listener planned cases: %#v", cases)
				}
				return
			}
			if test.wantWarning && !hasWarning(result, diag.CodePlanUnsupportedKind) {
				t.Fatalf("no VAR-PLAN-0012 warning; warnings: %#v", result.Warnings)
			}
			cases := routeCases(result)
			if len(cases) == 0 {
				t.Fatalf("no cases planned; findings: %#v", result.Unsupported)
			}
			redirects := 0
			for _, item := range cases {
				if item.Family == plan.FamilyHTTPRedirect {
					redirects++
					if item.Scheme != plan.SchemeHTTP {
						t.Fatalf("redirect case scheme = %q, want http", item.Scheme)
					}
					continue
				}
				if item.Scheme != test.wantScheme {
					t.Fatalf("scheme = %q, want %q", item.Scheme, test.wantScheme)
				}
				if test.wantScheme == plan.SchemeHTTPS && item.SNI != "app.example.com" {
					t.Fatalf("SNI = %q, want the host", item.SNI)
				}
			}
			if (redirects > 0) != test.wantRedirect {
				t.Fatalf("http-redirect cases = %d, want presence %v", redirects, test.wantRedirect)
			}
		})
	}
}

// TestGatewayCrossNamespaceParentRef covers a parentRef that names another
// namespace: it resolves against the Gateway of that namespace, and a
// non-Gateway parent is reported.
func TestGatewayCrossNamespaceParentRef(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
	route.ParentRefs = []gateway.ParentRef{{Name: "edge", Namespace: "other", SectionName: "https"}}
	edge := gatewayResource("edge", httpsListener("https", "app.example.com"))
	edge.Namespace = "other"
	result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route), edge}})
	cases := routeCases(result)
	if len(cases) == 0 {
		t.Fatalf("cross-namespace parentRef planned no cases; findings: %#v", result.Unsupported)
	}
	for _, item := range cases {
		if item.Family != plan.FamilyHTTPRedirect && item.Scheme != plan.SchemeHTTPS {
			t.Fatalf("cross-namespace listener did not set HTTPS: %#v", item)
		}
	}

	mesh := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
	mesh.ParentRefs = []gateway.ParentRef{{Name: "mesh", Kind: "Service", Group: "core.example.com"}}
	result = plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("mesh-route", mesh)}})
	if !hasFinding(result, diag.CodePlanUnsupportedKind) {
		t.Fatalf("non-Gateway parentRef was not reported; findings: %#v", result.Unsupported)
	}
}

// TestGatewaySkippedDocuments covers the maintainer contract: every document
// the Gateway API parser skipped becomes a VAR-PLAN-0012 warning.
func TestGatewaySkippedDocuments(t *testing.T) {
	result := plan.Build(nil, plan.Options{GatewaySkipped: []gateway.Skipped{
		{Kind: "ReferenceGrant", Namespace: "prod", Name: "grant"},
		{Kind: "ConfigMap"},
	}})
	if len(result.Warnings) != 2 {
		t.Fatalf("warnings = %#v, want one per skipped document", result.Warnings)
	}
	for _, warning := range result.Warnings {
		if warning.Code != diag.CodePlanUnsupportedKind {
			t.Fatalf("warning code = %s, want VAR-PLAN-0012", warning.Code)
		}
	}
	if result.Warnings[0].Ingress != "prod/grant" && result.Warnings[1].Ingress != "prod/grant" {
		t.Fatalf("the skipped identity is not named: %#v", result.Warnings)
	}
}

// TestGatewayDedupPrefersIngress covers the cross-source dedup of ADR 0015:
// only an Ingress-derived and an HTTPRoute-derived case of the same request
// shape merge, the Ingress is kept, and a note of the dropped case is lost.
func TestGatewayDedupPrefersIngress(t *testing.T) {
	checkout := ingress.Ingress{
		APIVersion: ingress.APIVersion, Kind: ingress.KindIngress,
		Namespace: "ns", Name: "checkout", ClassName: "nginx",
		Rules: []ingress.Rule{{Host: "shop.example.com", Paths: []ingress.Path{{Path: "/checkout", PathType: "Prefix"}}}},
	}
	route := &gateway.HTTPRoute{
		Hostnames:  []string{"shop.example.com"},
		ParentRefs: []gateway.ParentRef{{Name: "edge", SectionName: "http"}},
		Rules: []gateway.Rule{
			{
				Matches: []gateway.Match{pathMatch("PathPrefix", "/checkout")},
				Filters: []gateway.Filter{{Type: "RequestRedirect", RequestRedirect: &gateway.RequestRedirect{StatusCode: 301}}},
			},
			{Matches: []gateway.Match{pathMatch("PathPrefix", "/new-path")}},
		},
	}
	resources := []gateway.Resource{routeResource("checkout-converted", route), gatewayResource("edge", httpListener("http"))}
	result := plan.Build([]ingress.Ingress{checkout}, plan.Options{GatewayResources: resources})
	for _, item := range result.Cases {
		if item.Path == "/checkout" && strings.HasPrefix(item.Source.Ingress, "HTTPRoute ") {
			t.Fatalf("the equivalent HTTPRoute case was kept: %#v", item)
		}
		if strings.Contains(item.Note, "requestRedirect") {
			t.Fatalf("the note of the dropped case survived: %#v", item)
		}
	}
	keptNew := false
	for _, item := range result.Cases {
		if item.Path == "/new-path" && item.Source.Ingress == "HTTPRoute ns/checkout-converted" {
			keptNew = true
		}
	}
	if !keptNew {
		t.Fatal("the changed route surface (/new-path) was not planned")
	}

	twoRoutes := []gateway.Resource{
		routeResource("a", singleMatchRoute("shop.example.com", pathMatch("PathPrefix", "/checkout"))),
		routeResource("b", singleMatchRoute("shop.example.com", pathMatch("PathPrefix", "/checkout"))),
	}
	result = plan.Build(nil, plan.Options{GatewayResources: twoRoutes})
	sources := make(map[string]bool)
	for _, item := range routeCases(result) {
		if item.Family == plan.FamilyBase {
			sources[item.Source.Ingress] = true
		}
	}
	if len(sources) != 2 {
		t.Fatalf("two HTTPRoutes of the same shape merged: %v", sources)
	}

	twoIngresses := []ingress.Ingress{checkout, checkout}
	twoIngresses[1].Name = "checkout-copy"
	result = plan.Build(twoIngresses, plan.Options{})
	sources = make(map[string]bool)
	for _, item := range result.Cases {
		if item.Family == plan.FamilyBase && item.Path == "/checkout" {
			sources[item.Source.Ingress] = true
		}
	}
	if len(sources) != 2 {
		t.Fatalf("two Ingresses of the same shape merged: %v", sources)
	}
}

// TestGatewayProfileIndependence proves the generic case core runs the Gateway
// API routes regardless of the profile: only the plan label differs.
func TestGatewayProfileIndependence(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
	route.ParentRefs = []gateway.ParentRef{{Name: "edge"}}
	resources := []gateway.Resource{routeResource("route", route), gatewayResource("edge", httpsListener("https", "app.example.com"))}
	nginx := plan.Build(nil, plan.Options{GatewayResources: resources, Profile: plan.ProfileNginx})
	generic := plan.Build(nil, plan.Options{GatewayResources: resources, Profile: plan.ProfileGeneric})
	if !reflect.DeepEqual(nginx.Cases, generic.Cases) {
		t.Fatal("the profile changed the Gateway API cases")
	}
	if !reflect.DeepEqual(nginx.Unsupported, generic.Unsupported) || !reflect.DeepEqual(nginx.Warnings, generic.Warnings) {
		t.Fatal("the profile changed the Gateway API findings or warnings")
	}
}

// TestGatewaySyntheticFamilies proves the plan-wide families cover Gateway API
// hosts: head, host-variant, websocket-handshake and unmatched-route on a
// concrete host, default-backend per scheme, and no unmatched-route for a
// catch-all host.
func TestGatewaySyntheticFamilies(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
	route.ParentRefs = []gateway.ParentRef{{Name: "edge"}}
	resources := []gateway.Resource{routeResource("route", route), gatewayResource("edge", httpsListener("https", "app.example.com"))}
	result := plan.Build(nil, plan.Options{GatewayResources: resources})
	families := make(map[string]int)
	for _, item := range result.Cases {
		families[item.Family]++
	}
	for family, want := range map[string]int{
		plan.FamilyHead:               1,
		plan.FamilyHostVariant:        3,
		plan.FamilyWebsocketHandshake: 1,
		plan.FamilyUnmatchedRoute:     1,
		plan.FamilyDefaultBackend:     2,
	} {
		if families[family] != want {
			t.Fatalf("%s cases = %d, want %d", family, families[family], want)
		}
	}

	catchAll := singleMatchRoute("root.example.com", pathMatch("PathPrefix", "/"))
	result = plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("root", catchAll)}})
	for _, item := range result.Cases {
		if item.Family == plan.FamilyUnmatchedRoute {
			t.Fatalf("catch-all host planned an unmatched-route case: %#v", item)
		}
	}
}

// TestGatewayPathWithoutSlash covers the request-target validation shared with
// the Ingress path: a value without a leading / is a VAR-PLAN-0003 finding.
func TestGatewayPathWithoutSlash(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("Exact", "bad"))
	result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
	if !hasFinding(result, diag.CodePlanManifest) {
		t.Fatalf("no VAR-PLAN-0003 finding; findings: %#v", result.Unsupported)
	}
	if cases := routeCases(result); len(cases) != 0 {
		t.Fatalf("invalid path planned cases: %#v", cases)
	}
}

// TestGatewayNoRules covers an HTTPRoute without rules: VAR-PLAN-0008, the
// same code as an Ingress without a plannable path.
func TestGatewayNoRules(t *testing.T) {
	route := &gateway.HTTPRoute{Hostnames: []string{"app.example.com"}}
	result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
	if !hasFinding(result, diag.CodePlanNoPath) {
		t.Fatalf("no VAR-PLAN-0008 finding; findings: %#v", result.Unsupported)
	}
}

// TestGatewayMixedOrderIndependence proves the mixed-input plan is
// byte-identical in every input order: the Ingress order, the Gateway API
// resource order, and both profiles (ADR 0015, CONVENTIONS.md determinism).
func TestGatewayMixedOrderIndependence(t *testing.T) {
	ingresses := []ingress.Ingress{
		{
			APIVersion: ingress.APIVersion, Kind: ingress.KindIngress,
			Namespace: "ns", Name: "checkout", ClassName: "nginx",
			Rules: []ingress.Rule{{Host: "shop.example.com", Paths: []ingress.Path{{Path: "/checkout", PathType: "Prefix"}}}},
		},
		{
			APIVersion: ingress.APIVersion, Kind: ingress.KindIngress,
			Namespace: "ns", Name: "wild", ClassName: "nginx",
			Rules: []ingress.Rule{{Host: "*.wild.example.com", Paths: []ingress.Path{{Path: "/wild", PathType: "Prefix"}}}},
		},
	}
	converted := &gateway.HTTPRoute{
		Hostnames:  []string{"shop.example.com"},
		ParentRefs: []gateway.ParentRef{{Name: "edge", SectionName: "http"}},
		Rules: []gateway.Rule{
			{Matches: []gateway.Match{pathMatch("PathPrefix", "/checkout")}},
			{Matches: []gateway.Match{pathMatch("PathPrefix", "/new-path")}},
		},
	}
	tlsRoute := singleMatchRoute("secure.example.com", pathMatch("Exact", "/secure"))
	tlsRoute.ParentRefs = []gateway.ParentRef{{Name: "edge", SectionName: "https"}}
	wildRoute := singleMatchRoute("*.wild.example.com", pathMatch("PathPrefix", "/wild"))
	resources := []gateway.Resource{
		gatewayResource("edge", httpListener("http"), httpsListener("https", "secure.example.com")),
		routeResource("checkout-converted", converted),
		routeResource("secure", tlsRoute),
		routeResource("wild", wildRoute),
	}
	for _, profile := range []string{plan.ProfileNginx, plan.ProfileGeneric} {
		t.Run(profile, func(t *testing.T) {
			options := plan.Options{Profile: profile, GatewayResources: resources}
			baseline, err := renderPlanJSON(plan.Build(ingresses, options))
			if err != nil {
				t.Fatal(err)
			}
			rng := rand.New(rand.NewSource(20261213))
			for shuffle := 0; shuffle < 50; shuffle++ {
				shuffledIngresses := append([]ingress.Ingress(nil), ingresses...)
				rng.Shuffle(len(shuffledIngresses), func(i, j int) {
					shuffledIngresses[i], shuffledIngresses[j] = shuffledIngresses[j], shuffledIngresses[i]
				})
				shuffledResources := append([]gateway.Resource(nil), resources...)
				rng.Shuffle(len(shuffledResources), func(i, j int) {
					shuffledResources[i], shuffledResources[j] = shuffledResources[j], shuffledResources[i]
				})
				shuffledOptions := options
				shuffledOptions.GatewayResources = shuffledResources
				rendered, err := renderPlanJSON(plan.Build(shuffledIngresses, shuffledOptions))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(rendered, baseline) {
					t.Fatalf("shuffle %d changed the mixed plan", shuffle)
				}
			}
		})
	}
}

// manyHostnames returns n distinct concrete hostnames.
func manyHostnames(n int) []string {
	hostnames := make([]string, n)
	for index := range hostnames {
		hostnames[index] = fmt.Sprintf("h%d.example.com", index)
	}
	return hostnames
}

// manyMatches returns n distinct Exact matches.
func manyMatches(n int) []gateway.Match {
	matches := make([]gateway.Match, n)
	for index := range matches {
		matches[index] = pathMatch("Exact", fmt.Sprintf("/p%d", index))
	}
	return matches
}

// TestGatewayCaseBound proves the (host, match) pair bound: an input above it
// is refused whole with a VAR-PLAN-0003 error naming the route, exactly at it
// still plans, listener-hostname fan-out counts too, and the named route does
// not depend on the input order.
func TestGatewayCaseBound(t *testing.T) {
	big := &gateway.HTTPRoute{Hostnames: manyHostnames(101), Rules: []gateway.Rule{{Matches: manyMatches(100)}}}
	result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("big", big)}})
	if result.Err == nil {
		t.Fatal("10100 (host, match) pairs did not trip the bound")
	}
	var diagnostic *diag.Error
	if !errors.As(result.Err, &diagnostic) || diagnostic.Diagnostic.Code != diag.CodePlanManifest {
		t.Fatalf("err = %v, want a VAR-PLAN-0003 diagnostic", result.Err)
	}
	if !strings.Contains(result.Err.Error(), "ns/big") {
		t.Fatalf("bound error does not name the route: %v", result.Err)
	}
	if len(result.Cases) != 0 {
		t.Fatalf("bound error still planned %d cases", len(result.Cases))
	}

	atBound := &gateway.HTTPRoute{Hostnames: manyHostnames(100), Rules: []gateway.Rule{{Matches: manyMatches(100)}}}
	result = plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("bound", atBound)}})
	if result.Err != nil {
		t.Fatalf("exactly 10000 pairs tripped the bound: %v", result.Err)
	}
	if len(routeCases(result)) == 0 {
		t.Fatal("the at-bound input planned no cases")
	}

	listeners := make([]gateway.Listener, 101)
	for index := range listeners {
		listeners[index] = gateway.Listener{Name: fmt.Sprintf("l%d", index), Hostname: fmt.Sprintf("h%d.example.com", index), Port: 80, Protocol: "HTTP"}
	}
	fanout := &gateway.HTTPRoute{ParentRefs: []gateway.ParentRef{{Name: "edge"}}, Rules: []gateway.Rule{{Matches: manyMatches(100)}}}
	result = plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("fanout", fanout), gatewayResource("edge", listeners...)}})
	if result.Err == nil {
		t.Fatal("listener-hostname fan-out above the bound did not trip it")
	}

	routeA := routeResource("a", &gateway.HTTPRoute{Hostnames: manyHostnames(60), Rules: []gateway.Rule{{Matches: manyMatches(100)}}})
	routeB := routeResource("b", &gateway.HTTPRoute{Hostnames: manyHostnames(60), Rules: []gateway.Rule{{Matches: manyMatches(100)}}})
	forward := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeA, routeB}})
	reversed := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeB, routeA}})
	if forward.Err == nil || reversed.Err == nil {
		t.Fatal("two 6000-pair routes did not trip the bound")
	}
	if forward.Err.Error() != reversed.Err.Error() {
		t.Fatalf("bound error depends on input order: %q vs %q", forward.Err, reversed.Err)
	}
}

// TestGatewayCatchAll proves a rule marks its host catch-all only when it really
// serves every unknown path: a method, header or query restriction disqualifies
// the match, a rejected rule never marks catch-all, and the omitted path, type
// and value defaults (PathPrefix /) do.
func TestGatewayCatchAll(t *testing.T) {
	zero := 0
	rootPath := &gateway.PathMatch{Type: "PathPrefix", Value: "/"}
	tests := []struct {
		name          string
		rule          gateway.Rule
		wantUnmatched bool
	}{
		{"PathPrefix root", gateway.Rule{Matches: []gateway.Match{pathMatch("PathPrefix", "/")}}, false},
		{"no matches", gateway.Rule{}, false},
		{"nil path", gateway.Rule{Matches: []gateway.Match{{}}}, false},
		{"empty type and value", gateway.Rule{Matches: []gateway.Match{{Path: &gateway.PathMatch{}}}}, false},
		{"empty value", gateway.Rule{Matches: []gateway.Match{pathMatch("PathPrefix", "")}}, false},
		{"method restricted", gateway.Rule{Matches: []gateway.Match{{Path: rootPath, Method: "GET"}}}, true},
		{"header restricted", gateway.Rule{Matches: []gateway.Match{{Path: rootPath, Headers: []gateway.HeaderMatch{{Name: "x-canary", Value: "true"}}}}}, true},
		{"query restricted", gateway.Rule{Matches: []gateway.Match{{Path: rootPath, QueryParams: []gateway.QueryParamMatch{{Name: "session", Value: "sticky"}}}}}, true},
		{"unsupported filter", gateway.Rule{Matches: []gateway.Match{pathMatch("PathPrefix", "/")}, Filters: []gateway.Filter{{Type: "RequestHeaderModifier", RequestHeaderModifier: &gateway.HeaderModifier{}}}}, true},
		{"zero weight backends", gateway.Rule{Matches: []gateway.Match{pathMatch("PathPrefix", "/")}, BackendRefs: []gateway.BackendRef{{Name: "app", Weight: &zero}}}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := &gateway.HTTPRoute{Hostnames: []string{"app.example.com"}, Rules: []gateway.Rule{test.rule}}
			result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
			unmatched := false
			for _, item := range result.Cases {
				if item.Family == plan.FamilyUnmatchedRoute {
					unmatched = true
				}
			}
			if unmatched != test.wantUnmatched {
				t.Fatalf("unmatched-route present = %v, want %v", unmatched, test.wantUnmatched)
			}
		})
	}
}

// TestGatewayTLSModeDefault proves an HTTPS listener whose tls.mode is omitted
// (nil tls or an empty mode) is Terminate, the Gateway API default: it plans
// HTTPS with SNI and the plain-HTTP redirect.
func TestGatewayTLSModeDefault(t *testing.T) {
	for _, tls := range []*gateway.TLS{nil, {}} {
		listener := gateway.Listener{Name: "https", Hostname: "app.example.com", Port: 443, Protocol: "HTTPS", TLS: tls}
		route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
		route.ParentRefs = []gateway.ParentRef{{Name: "edge"}}
		result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route), gatewayResource("edge", listener)}})
		cases := routeCases(result)
		if len(cases) == 0 {
			t.Fatalf("omitted TLS mode planned no cases; findings: %#v", result.Unsupported)
		}
		redirects := 0
		for _, item := range cases {
			if item.Family == plan.FamilyHTTPRedirect {
				redirects++
				continue
			}
			if item.Scheme != plan.SchemeHTTPS || item.SNI != "app.example.com" {
				t.Fatalf("omitted TLS mode case = %#v, want HTTPS with SNI", item)
			}
		}
		if redirects == 0 {
			t.Fatal("omitted TLS mode planned no plain-HTTP redirect")
		}
	}
}

// TestGatewayInvalidHostname proves an empty hostname, a bare wildcard, or a
// hostname with a space, slash or control byte is a VAR-PLAN-0003 finding and
// never a case, while a valid sibling hostname still plans.
func TestGatewayInvalidHostname(t *testing.T) {
	route := &gateway.HTTPRoute{
		Hostnames: []string{"", "*", "bad host", "bad/host", "bad\x00host", "a?b.example.com", "a@b.example.com", "a_b.example.com", "ok.example.com"},
		Rules:     []gateway.Rule{{Matches: []gateway.Match{pathMatch("Exact", "/ok")}}},
	}
	result := plan.Build(nil, plan.Options{GatewayResources: []gateway.Resource{routeResource("route", route)}})
	manifest := 0
	for _, finding := range result.Unsupported {
		if finding.Code == diag.CodePlanManifest {
			manifest++
		}
	}
	if manifest != 8 {
		t.Fatalf("VAR-PLAN-0003 findings = %d, want 8; findings: %#v", manifest, result.Unsupported)
	}
	cases := routeCases(result)
	if len(cases) == 0 {
		t.Fatal("the valid sibling hostname planned no cases")
	}
	for _, item := range cases {
		if item.Host != "ok.example.com" {
			t.Fatalf("invalid hostname planned a case: %#v", item)
		}
	}
}

// TestGatewayDuplicateGateway proves two Gateway resources with the same
// namespace/name are reported and none of them is used, order-independently:
// the route falls back to plain HTTP without a redirect.
func TestGatewayDuplicateGateway(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
	route.ParentRefs = []gateway.ParentRef{{Name: "edge"}}
	httpEdge := gatewayResource("edge", httpListener("http"))
	httpsEdge := gatewayResource("edge", httpsListener("https", "app.example.com"))
	resources := []gateway.Resource{routeResource("route", route), httpEdge, httpsEdge}
	result := plan.Build(nil, plan.Options{GatewayResources: resources})
	named := false
	for _, warning := range result.Warnings {
		if warning.Code == diag.CodePlanUnsupportedKind && strings.Contains(warning.Message, "ns/edge") && strings.Contains(warning.Message, "more than once") {
			named = true
		}
	}
	if !named {
		t.Fatalf("duplicate Gateway not reported; warnings: %#v", result.Warnings)
	}
	for _, item := range routeCases(result) {
		if item.Scheme != plan.SchemeHTTP || item.Family == plan.FamilyHTTPRedirect {
			t.Fatalf("a duplicate Gateway was still used: %#v", item)
		}
	}
	reversed := []gateway.Resource{httpsEdge, httpEdge, routeResource("route", route)}
	first, err := renderPlanJSON(result)
	if err != nil {
		t.Fatal(err)
	}
	second, err := renderPlanJSON(plan.Build(nil, plan.Options{GatewayResources: reversed}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("the duplicate-Gateway plan depends on the input order")
	}
}

// TestGatewayMissingParentRefWarning proves a parentRef naming a Gateway that is
// not in the input gets its own warning even when another parentRef resolves.
func TestGatewayMissingParentRefWarning(t *testing.T) {
	route := singleMatchRoute("app.example.com", pathMatch("PathPrefix", "/api"))
	route.ParentRefs = []gateway.ParentRef{{Name: "absent"}, {Name: "edge"}}
	resources := []gateway.Resource{routeResource("route", route), gatewayResource("edge", httpListener("http"))}
	result := plan.Build(nil, plan.Options{GatewayResources: resources})
	named := false
	for _, warning := range result.Warnings {
		if warning.Code == diag.CodePlanUnsupportedKind && strings.Contains(warning.Message, "absent") {
			named = true
		}
	}
	if !named {
		t.Fatalf("the missing parentRef was not reported; warnings: %#v", result.Warnings)
	}
	if len(routeCases(result)) == 0 {
		t.Fatal("the resolving parentRef planned no cases")
	}
}

// TestGatewayDedupStructural proves cross-source dedup classifies cases
// structurally, not by the Source label: an Ingress whose bare name collides
// with the synthetic source stays the reference, and an Ingress whose name
// starts with the HTTPRoute prefix is not treated as route-derived.
func TestGatewayDedupStructural(t *testing.T) {
	paths := []ingress.Path{{Path: "/checkout", PathType: "Prefix"}}
	spoof := ingress.Ingress{
		APIVersion: ingress.APIVersion, Kind: ingress.KindIngress, Name: "varco",
		Rules: []ingress.Rule{{Host: "shop.example.com", Paths: paths}},
	}
	route := singleMatchRoute("shop.example.com", pathMatch("PathPrefix", "/checkout"))
	result := plan.Build([]ingress.Ingress{spoof}, plan.Options{GatewayResources: []gateway.Resource{routeResource("converted", route)}})
	for _, item := range result.Cases {
		if item.Path == "/checkout" && strings.HasPrefix(item.Source.Ingress, "HTTPRoute ") {
			t.Fatalf("the equivalent HTTPRoute case was not dropped for an Ingress named varco: %#v", item)
		}
	}

	lookalike := ingress.Ingress{
		APIVersion: ingress.APIVersion, Kind: ingress.KindIngress, Name: "HTTPRoute lookalike",
		Rules: []ingress.Rule{{Host: "shop.example.com", Paths: paths}},
	}
	plain := ingress.Ingress{
		APIVersion: ingress.APIVersion, Kind: ingress.KindIngress, Namespace: "ns", Name: "checkout",
		Rules: []ingress.Rule{{Host: "shop.example.com", Paths: paths}},
	}
	result = plan.Build([]ingress.Ingress{plain, lookalike}, plan.Options{})
	sources := make(map[string]bool)
	for _, item := range result.Cases {
		if item.Family == plan.FamilyBase && item.Path == "/checkout" {
			sources[item.Source.Ingress] = true
		}
	}
	if len(sources) != 2 {
		t.Fatalf("the lookalike Ingress was dropped as route-derived: %v", sources)
	}
}
