// Package gateway parses Kubernetes Gateway API manifests into a small model.
//
// The parser is pure: callers pass bytes, the package performs no I/O and
// never reads the network. It understands apiVersion gateway.networking.k8s.io/v1
// with kind HTTPRoute, kind Gateway, kind List, and multi-document streams.
// A document of another kind is skipped and reported as a VAR-PLAN-0012
// warning, so nothing is silently dropped; Ingress documents are owned by the
// Ingress parser and are skipped silently.
package gateway

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/ingress"
)

const (
	// APIVersion is the only Gateway API version varco understands.
	APIVersion = "gateway.networking.k8s.io/v1"
	// MaxInputBytes is the manifest input cap shared with the Ingress parser.
	MaxInputBytes = ingress.MaxInputBytes

	// maxSkippedKindLength bounds the kind echoed for a skipped document: the
	// kind comes from untrusted input, so a huge value must not bloat the report.
	maxSkippedKindLength = 64
	// maxSkippedNameLength bounds the namespace and name echoed for a skipped
	// document, matching the Kubernetes length limit for both.
	maxSkippedNameLength = 253
)

// Recognized resource kinds.
const (
	// KindHTTPRoute is the Gateway API HTTPRoute kind.
	KindHTTPRoute = "HTTPRoute"
	// KindGateway is the Gateway API Gateway kind.
	KindGateway = "Gateway"
	// KindList is a Kubernetes list, for example the output of `kubectl get -o yaml`.
	KindList = "List"
)

// Resource is one Gateway API resource reduced to the fields varco plans from.
// Exactly one of HTTPRoute and Gateway is set, matching Kind.
type Resource struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Namespace  string     `json:"namespace,omitempty"`
	Name       string     `json:"name"`
	HTTPRoute  *HTTPRoute `json:"httpRoute,omitempty"`
	Gateway    *Gateway   `json:"gateway,omitempty"`
}

// Key returns the "namespace/name" identity used by plan sources and findings.
// It is the bare name when the manifest declares no namespace.
func (r Resource) Key() string {
	if r.Namespace == "" {
		return r.Name
	}
	return r.Namespace + "/" + r.Name
}

// Skipped is one document whose kind varco does not plan. Parse reports skipped
// documents in document order so an unsupported kind is never silently dropped.
// Ingress documents are owned by the Ingress parser and are not reported here.
type Skipped struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
}

// Key returns the "namespace/name" identity used by plan findings. It is the
// bare name when the manifest declares no namespace, and empty when the
// document declares no name.
func (s Skipped) Key() string {
	if s.Namespace == "" {
		return s.Name
	}
	return s.Namespace + "/" + s.Name
}

// HTTPRoute is one HTTPRoute resource reduced to its routing fields.
type HTTPRoute struct {
	Hostnames  []string    `json:"hostnames,omitempty"`
	ParentRefs []ParentRef `json:"parentRefs,omitempty"`
	Rules      []Rule      `json:"rules,omitempty"`
}

// ParentRef is one spec.parentRefs entry attaching the route to a parent.
type ParentRef struct {
	Group       string `json:"group,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Name        string `json:"name"`
	SectionName string `json:"sectionName,omitempty"`
	Port        int    `json:"port,omitempty"`
}

// Rule is one spec.rules entry.
type Rule struct {
	Matches     []Match      `json:"matches,omitempty"`
	Filters     []Filter     `json:"filters,omitempty"`
	BackendRefs []BackendRef `json:"backendRefs,omitempty"`
}

// Match is one rule match; every declared field must match the request.
type Match struct {
	Path        *PathMatch        `json:"path,omitempty"`
	Headers     []HeaderMatch     `json:"headers,omitempty"`
	QueryParams []QueryParamMatch `json:"queryParams,omitempty"`
	Method      string            `json:"method,omitempty"`
}

// PathMatch is one HTTP path match.
type PathMatch struct {
	Type  string `json:"type,omitempty"`
	Value string `json:"value"`
}

// HeaderMatch is one HTTP header match.
type HeaderMatch struct {
	Type  string `json:"type,omitempty"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// QueryParamMatch is one HTTP query parameter match.
type QueryParamMatch struct {
	Type  string `json:"type,omitempty"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// BackendRef is one backend the rule forwards matched requests to.
type BackendRef struct {
	Group     string   `json:"group,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Namespace string   `json:"namespace,omitempty"`
	Name      string   `json:"name"`
	Port      int      `json:"port,omitempty"`
	Weight    *int     `json:"weight,omitempty"`
	Filters   []Filter `json:"filters,omitempty"`
}

// Filter is one rule filter. The payloads are copied verbatim; the planner
// decides which of them it can test black-box.
type Filter struct {
	Type                   string           `json:"type"`
	RequestHeaderModifier  *HeaderModifier  `json:"requestHeaderModifier,omitempty"`
	ResponseHeaderModifier *HeaderModifier  `json:"responseHeaderModifier,omitempty"`
	RequestRedirect        *RequestRedirect `json:"requestRedirect,omitempty"`
	URLRewrite             *URLRewrite      `json:"urlRewrite,omitempty"`
	// shortcut: requestMirror fraction/percent not captured, add when the planner supports mirroring.
	RequestMirror *BackendRef      `json:"requestMirror,omitempty"`
	ExtensionRef  *ObjectReference `json:"extensionRef,omitempty"`
}

// HeaderModifier sets, adds and removes HTTP headers.
type HeaderModifier struct {
	Set    []Header `json:"set,omitempty"`
	Add    []Header `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

// Header is one header name/value pair.
type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// RequestRedirect is one requestRedirect filter payload.
type RequestRedirect struct {
	Scheme     string        `json:"scheme,omitempty"`
	Hostname   string        `json:"hostname,omitempty"`
	Port       int           `json:"port,omitempty"`
	Path       *PathModifier `json:"path,omitempty"`
	StatusCode int           `json:"statusCode,omitempty"`
}

// URLRewrite is one urlRewrite filter payload.
type URLRewrite struct {
	Hostname string        `json:"hostname,omitempty"`
	Path     *PathModifier `json:"path,omitempty"`
}

// PathModifier replaces the request path.
type PathModifier struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// ObjectReference names another Kubernetes object.
type ObjectReference struct {
	Group     string `json:"group,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Gateway is one Gateway resource reduced to its listener fields.
type Gateway struct {
	ClassName string     `json:"className"`
	Listeners []Listener `json:"listeners,omitempty"`
}

// Listener is one spec.listeners entry.
type Listener struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname,omitempty"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	TLS      *TLS   `json:"tls,omitempty"`
}

// TLS is one listener TLS configuration.
type TLS struct {
	Mode            string            `json:"mode,omitempty"`
	CertificateRefs []ObjectReference `json:"certificateRefs,omitempty"`
}

// Parse decodes every document in r and returns the Gateway API resources
// found, in document order, together with the documents it skipped, also in
// document order. A document of a kind other than HTTPRoute, Gateway or List is
// skipped and reported as a VAR-PLAN-0012 warning, so an unsupported kind is
// never silently dropped; an Ingress document is skipped silently because the
// Ingress parser owns it. An HTTPRoute or Gateway that uses an API version
// other than gateway.networking.k8s.io/v1 is refused with a VAR-PLAN-0003
// diagnostic, so v1beta1 is never silently planned with v1 semantics.
func Parse(r io.Reader) ([]Resource, []Skipped, error) {
	content, err := io.ReadAll(io.LimitReader(r, MaxInputBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(content) > MaxInputBytes {
		return nil, nil, manifestError("manifest input exceeds the %d-byte limit", MaxInputBytes)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(content))
	var resources []Resource
	var skipped []Skipped
	for index := 1; ; index++ {
		var document yaml.Node
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			return resources, skipped, nil
		}
		if err != nil {
			return nil, nil, documentError(index, err)
		}
		if err := ingress.ValidateDocument(document); err != nil {
			return nil, nil, documentError(index, err)
		}
		found, dropped, err := parseRoot(document)
		if err != nil {
			return nil, nil, documentError(index, err)
		}
		resources = append(resources, found...)
		skipped = append(skipped, dropped...)
	}
}

// documentError names the document a manifest failure comes from. The
// diagnostic code stays first, so every manifest failure reads the same way:
// VAR-PLAN-0003: document 1: ...
func documentError(index int, err error) error {
	var diagnostic *diag.Error
	if errors.As(err, &diagnostic) {
		prefixed := diagnostic.Diagnostic
		prefixed.Message = fmt.Sprintf("document %d: %s", index, prefixed.Message)
		return &diag.Error{Diagnostic: prefixed, Cause: err}
	}
	return manifestError("document %d: %v", index, err)
}

func parseRoot(document yaml.Node) ([]Resource, []Skipped, error) {
	root, ok := documentRoot(document)
	if !ok {
		return nil, nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil, manifestError("document is not a Kubernetes object")
	}
	// The apiVersion/kind header is decoded first, so the kind decides which
	// typed shape the body is decoded into.
	var header rawHeader
	if err := root.Decode(&header); err != nil {
		return nil, nil, manifestError("cannot decode resource header: %v", err)
	}
	switch header.Kind {
	case KindList:
		return parseList(root)
	case KindHTTPRoute:
		if header.APIVersion != APIVersion {
			return nil, nil, unsupportedAPIVersion(header.Kind, header.APIVersion)
		}
		var raw rawHTTPRoute
		if err := root.Decode(&raw); err != nil {
			return nil, nil, manifestError("cannot decode resource: %v", err)
		}
		return []Resource{raw.resource()}, nil, nil
	case KindGateway:
		if header.APIVersion != APIVersion {
			return nil, nil, unsupportedAPIVersion(header.Kind, header.APIVersion)
		}
		var raw rawGateway
		if err := root.Decode(&raw); err != nil {
			return nil, nil, manifestError("cannot decode resource: %v", err)
		}
		return []Resource{raw.resource()}, nil, nil
	case ingress.KindIngress:
		// The Ingress parser owns Ingress documents; skip them silently.
		return nil, nil, nil
	default:
		return nil, []Skipped{skippedObject(root, header.Kind)}, nil
	}
}

// skippedObject records the identity of an unsupported document. The kind,
// namespace and name come from untrusted input, so each is bounded and stripped
// of control characters; the identity is best-effort, since the document is
// skipped regardless of its body.
func skippedObject(root yaml.Node, kind string) Skipped {
	skipped := Skipped{Kind: boundSkipped(kind, maxSkippedKindLength)}
	if metadata, ok := mappingValue(root, "metadata"); ok {
		var raw rawMetadata
		if err := metadata.Decode(&raw); err == nil {
			skipped.Namespace = boundSkipped(raw.Namespace, maxSkippedNameLength)
			skipped.Name = boundSkipped(raw.Name, maxSkippedNameLength)
		}
	}
	return skipped
}

// boundSkipped caps the length of an identity value echoed for a skipped
// document and drops its control characters.
func boundSkipped(value string, limit int) string {
	if len(value) > limit {
		// Cutting by bytes may split a rune; drop the partial one.
		value = strings.ToValidUTF8(value[:limit], "")
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

// parseList walks the items of a kind: List document without decoding them into
// typed structs first. The document validation performed first bounds this
// recursion. Items supplied through a YAML merge key are refused, since the
// walk would silently lose them.
func parseList(root yaml.Node) ([]Resource, []Skipped, error) {
	items, ok := mappingValue(root, "items")
	if !ok {
		if hasMergeKey(root) {
			return nil, nil, manifestError("List items must be declared explicitly, not through a YAML merge key")
		}
		return nil, nil, nil
	}
	// An alias or other non-list value would be walked as empty and lose routes.
	if items.Kind != yaml.SequenceNode && items.Tag != "!!null" {
		return nil, nil, manifestError("List items must be a literal list")
	}
	var resources []Resource
	var skipped []Skipped
	for _, item := range items.Content {
		found, dropped, err := parseRoot(*item)
		if err != nil {
			return nil, nil, err
		}
		resources = append(resources, found...)
		skipped = append(skipped, dropped...)
	}
	return resources, skipped, nil
}

// mappingValue returns the value node of a key in a mapping node.
func mappingValue(node yaml.Node, key string) (yaml.Node, bool) {
	if node.Kind != yaml.MappingNode {
		return yaml.Node{}, false
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return *node.Content[index+1], true
		}
	}
	return yaml.Node{}, false
}

// hasMergeKey reports whether a mapping node carries a YAML merge key (<<).
func hasMergeKey(node yaml.Node) bool {
	for index := 0; index < len(node.Content); index += 2 {
		key := node.Content[index]
		if key.Kind == yaml.ScalarNode && key.Value == "<<" && key.Tag == "!!merge" {
			return true
		}
	}
	return false
}

// documentRoot unwraps the document node and reports whether it holds content.
func documentRoot(document yaml.Node) (yaml.Node, bool) {
	node := document
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return yaml.Node{}, false
		}
		node = *node.Content[0]
	}
	if node.Kind == 0 {
		return yaml.Node{}, false
	}
	if node.Kind == yaml.ScalarNode && (node.Tag == "!!null" || node.Value == "") {
		return yaml.Node{}, false
	}
	return node, true
}

func unsupportedAPIVersion(kind, apiVersion string) error {
	return manifestError("unsupported %s apiVersion %q; only %s is supported", kind, apiVersion, APIVersion)
}

// manifestError builds a VAR-PLAN-0003 diagnostic error.
func manifestError(format string, args ...any) error {
	return diagnosticError(diag.CodePlanManifest, format, args...)
}

func diagnosticError(code diag.Code, format string, args ...any) error {
	message := fmt.Sprintf(format, args...)
	diagnostic, err := diag.New(code, message)
	if err != nil {
		return errors.New(message)
	}
	return &diag.Error{Diagnostic: diagnostic}
}

// rawHeader is the apiVersion/kind pair that decides whether a document is
// worth decoding into a typed shape.
type rawHeader struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
}

type rawMetadata struct {
	Namespace string `yaml:"namespace"`
	Name      string `yaml:"name"`
}

// rawHTTPRoute is the wire shape of one HTTPRoute document.
type rawHTTPRoute struct {
	APIVersion string           `yaml:"apiVersion"`
	Kind       string           `yaml:"kind"`
	Metadata   rawMetadata      `yaml:"metadata"`
	Spec       rawHTTPRouteSpec `yaml:"spec"`
}

type rawHTTPRouteSpec struct {
	Hostnames  []string       `yaml:"hostnames"`
	ParentRefs []rawParentRef `yaml:"parentRefs"`
	Rules      []rawRule      `yaml:"rules"`
}

type rawParentRef struct {
	Group       string `yaml:"group"`
	Kind        string `yaml:"kind"`
	Namespace   string `yaml:"namespace"`
	Name        string `yaml:"name"`
	SectionName string `yaml:"sectionName"`
	Port        int    `yaml:"port"`
}

type rawRule struct {
	Matches     []rawMatch      `yaml:"matches"`
	Filters     []rawFilter     `yaml:"filters"`
	BackendRefs []rawBackendRef `yaml:"backendRefs"`
}

type rawMatch struct {
	Path        *rawPathMatch        `yaml:"path"`
	Headers     []rawHeaderMatch     `yaml:"headers"`
	QueryParams []rawQueryParamMatch `yaml:"queryParams"`
	Method      string               `yaml:"method"`
}

type rawPathMatch struct {
	Type  string `yaml:"type"`
	Value string `yaml:"value"`
}

type rawHeaderMatch struct {
	Type  string `yaml:"type"`
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type rawQueryParamMatch struct {
	Type  string `yaml:"type"`
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type rawBackendRef struct {
	Group     string      `yaml:"group"`
	Kind      string      `yaml:"kind"`
	Namespace string      `yaml:"namespace"`
	Name      string      `yaml:"name"`
	Port      int         `yaml:"port"`
	Weight    *int        `yaml:"weight"`
	Filters   []rawFilter `yaml:"filters"`
}

func (raw rawBackendRef) convert() BackendRef {
	ref := BackendRef{Group: raw.Group, Kind: raw.Kind, Namespace: raw.Namespace, Name: raw.Name, Port: raw.Port, Weight: raw.Weight}
	for _, filter := range raw.Filters {
		ref.Filters = append(ref.Filters, filter.convert())
	}
	return ref
}

type rawFilter struct {
	Type                   string              `yaml:"type"`
	RequestHeaderModifier  *rawHeaderModifier  `yaml:"requestHeaderModifier"`
	ResponseHeaderModifier *rawHeaderModifier  `yaml:"responseHeaderModifier"`
	RequestRedirect        *rawRequestRedirect `yaml:"requestRedirect"`
	URLRewrite             *rawURLRewrite      `yaml:"urlRewrite"`
	RequestMirror          *rawMirror          `yaml:"requestMirror"`
	ExtensionRef           *rawObjectReference `yaml:"extensionRef"`
}

type rawMirror struct {
	BackendRef rawBackendRef `yaml:"backendRef"`
}

type rawHeaderModifier struct {
	Set    []rawHeaderValue `yaml:"set"`
	Add    []rawHeaderValue `yaml:"add"`
	Remove []string         `yaml:"remove"`
}

type rawHeaderValue struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type rawRequestRedirect struct {
	Scheme     string           `yaml:"scheme"`
	Hostname   string           `yaml:"hostname"`
	Port       int              `yaml:"port"`
	Path       *rawPathModifier `yaml:"path"`
	StatusCode int              `yaml:"statusCode"`
}

type rawURLRewrite struct {
	Hostname string           `yaml:"hostname"`
	Path     *rawPathModifier `yaml:"path"`
}

type rawPathModifier struct {
	Type  string `yaml:"type"`
	Value string `yaml:"value"`
}

type rawObjectReference struct {
	Group     string `yaml:"group"`
	Kind      string `yaml:"kind"`
	Namespace string `yaml:"namespace"`
	Name      string `yaml:"name"`
}

func (raw rawHTTPRoute) resource() Resource {
	route := HTTPRoute{Hostnames: append([]string(nil), raw.Spec.Hostnames...)}
	for _, ref := range raw.Spec.ParentRefs {
		route.ParentRefs = append(route.ParentRefs, ParentRef(ref))
	}
	for _, rule := range raw.Spec.Rules {
		route.Rules = append(route.Rules, rule.convert())
	}
	return Resource{
		APIVersion: raw.APIVersion,
		Kind:       raw.Kind,
		Namespace:  raw.Metadata.Namespace,
		Name:       raw.Metadata.Name,
		HTTPRoute:  &route,
	}
}

func (raw rawRule) convert() Rule {
	var rule Rule
	for _, match := range raw.Matches {
		converted := Match{Method: match.Method}
		if match.Path != nil {
			path := PathMatch(*match.Path)
			converted.Path = &path
		}
		for _, header := range match.Headers {
			converted.Headers = append(converted.Headers, HeaderMatch(header))
		}
		for _, param := range match.QueryParams {
			converted.QueryParams = append(converted.QueryParams, QueryParamMatch(param))
		}
		rule.Matches = append(rule.Matches, converted)
	}
	for _, filter := range raw.Filters {
		rule.Filters = append(rule.Filters, filter.convert())
	}
	for _, ref := range raw.BackendRefs {
		rule.BackendRefs = append(rule.BackendRefs, ref.convert())
	}
	return rule
}

func (raw rawFilter) convert() Filter {
	filter := Filter{Type: raw.Type}
	if raw.RequestHeaderModifier != nil {
		filter.RequestHeaderModifier = raw.RequestHeaderModifier.convert()
	}
	if raw.ResponseHeaderModifier != nil {
		filter.ResponseHeaderModifier = raw.ResponseHeaderModifier.convert()
	}
	if raw.RequestRedirect != nil {
		filter.RequestRedirect = raw.RequestRedirect.convert()
	}
	if raw.URLRewrite != nil {
		filter.URLRewrite = raw.URLRewrite.convert()
	}
	if raw.RequestMirror != nil {
		ref := raw.RequestMirror.BackendRef.convert()
		filter.RequestMirror = &ref
	}
	if raw.ExtensionRef != nil {
		ref := ObjectReference(*raw.ExtensionRef)
		filter.ExtensionRef = &ref
	}
	return filter
}

func (raw *rawHeaderModifier) convert() *HeaderModifier {
	modifier := &HeaderModifier{Remove: append([]string(nil), raw.Remove...)}
	for _, header := range raw.Set {
		modifier.Set = append(modifier.Set, Header(header))
	}
	for _, header := range raw.Add {
		modifier.Add = append(modifier.Add, Header(header))
	}
	return modifier
}

func (raw *rawRequestRedirect) convert() *RequestRedirect {
	redirect := &RequestRedirect{Scheme: raw.Scheme, Hostname: raw.Hostname, Port: raw.Port, StatusCode: raw.StatusCode}
	if raw.Path != nil {
		path := PathModifier(*raw.Path)
		redirect.Path = &path
	}
	return redirect
}

func (raw *rawURLRewrite) convert() *URLRewrite {
	rewrite := &URLRewrite{Hostname: raw.Hostname}
	if raw.Path != nil {
		path := PathModifier(*raw.Path)
		rewrite.Path = &path
	}
	return rewrite
}

// rawGateway is the wire shape of one Gateway document.
type rawGateway struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Metadata   rawMetadata    `yaml:"metadata"`
	Spec       rawGatewaySpec `yaml:"spec"`
}

type rawGatewaySpec struct {
	GatewayClassName string        `yaml:"gatewayClassName"`
	Listeners        []rawListener `yaml:"listeners"`
}

type rawListener struct {
	Name     string  `yaml:"name"`
	Hostname string  `yaml:"hostname"`
	Port     int     `yaml:"port"`
	Protocol string  `yaml:"protocol"`
	TLS      *rawTLS `yaml:"tls"`
}

type rawTLS struct {
	Mode            string               `yaml:"mode"`
	CertificateRefs []rawObjectReference `yaml:"certificateRefs"`
}

func (raw rawGateway) resource() Resource {
	gateway := Gateway{ClassName: raw.Spec.GatewayClassName}
	for _, listener := range raw.Spec.Listeners {
		converted := Listener{Name: listener.Name, Hostname: listener.Hostname, Port: listener.Port, Protocol: listener.Protocol}
		if listener.TLS != nil {
			tls := TLS{Mode: listener.TLS.Mode}
			for _, ref := range listener.TLS.CertificateRefs {
				tls.CertificateRefs = append(tls.CertificateRefs, ObjectReference(ref))
			}
			converted.TLS = &tls
		}
		gateway.Listeners = append(gateway.Listeners, converted)
	}
	return Resource{
		APIVersion: raw.APIVersion,
		Kind:       raw.Kind,
		Namespace:  raw.Metadata.Namespace,
		Name:       raw.Metadata.Name,
		Gateway:    &gateway,
	}
}
