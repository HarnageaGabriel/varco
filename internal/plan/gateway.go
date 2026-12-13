package plan

import (
	"fmt"
	"sort"
	"strings"

	"github.com/HarnageaGabriel/varco/internal/diag"
	"github.com/HarnageaGabriel/varco/internal/gateway"
)

// Gateway API planning (ADR 0015): HTTPRoute rules feed the same generic case
// core as Ingress paths, regardless of the selected profile. Nothing is guessed
// per field; what varco cannot plan is reported as a finding, never silently
// planned. The old side stays the reference: an HTTPRoute case whose request
// shape equals an Ingress case is dropped in favor of the Ingress case.

// gatewayAPIGroup is the core Gateway API group; an empty group means core too.
const gatewayAPIGroup = "gateway.networking.k8s.io"

// addGatewayCases plans the parsed Gateway API resources and reports the
// documents the parser skipped. With no Gateway API input it changes nothing,
// so an Ingress-only plan stays byte-identical.
func (b *builder) addGatewayCases() {
	for _, skipped := range b.options.GatewaySkipped {
		warning := Warning{
			Code:    diag.CodePlanUnsupportedKind,
			Message: fmt.Sprintf("kind %q is not an HTTPRoute, Gateway or List; varco skips the document", skipped.Kind),
		}
		if key := skipped.Key(); key != "" {
			warning.Ingress = key
		}
		b.addWarning(warning)
	}
	if len(b.options.GatewayResources) == 0 {
		return
	}
	gateways := make(map[string]*gateway.Gateway)
	for index := range b.options.GatewayResources {
		resource := &b.options.GatewayResources[index]
		if resource.Gateway != nil {
			gateways[resource.Key()] = resource.Gateway
		}
	}
	for index := range b.options.GatewayResources {
		resource := &b.options.GatewayResources[index]
		if resource.HTTPRoute != nil {
			b.addHTTPRoute(resource, gateways)
		}
	}
}

// addHTTPRoute plans one HTTPRoute: resolve its listeners and hostnames, then
// walk the rules. The scheme, SNI and the plain-HTTP redirect come only from
// the parent Gateway listeners (ADR 0015).
func (b *builder) addHTTPRoute(resource *gateway.Resource, gateways map[string]*gateway.Gateway) {
	sourceKey := httpRouteSourcePrefix + resource.Key()
	listeners := b.routeListeners(resource, gateways, sourceKey)
	tls := false
	supported := false
	for _, listener := range listeners {
		switch {
		case listener.Protocol == "HTTP":
			supported = true
		case listener.Protocol == "HTTPS" && listener.TLS != nil && listener.TLS.Mode == "Terminate":
			supported = true
			tls = true
		case listener.Protocol == "HTTPS":
			mode := ""
			if listener.TLS != nil {
				mode = listener.TLS.Mode
			}
			b.addFinding(Finding{
				Code:    diag.CodePlanUnsupportedKind,
				Ingress: sourceKey,
				Message: fmt.Sprintf("listener %q is HTTPS with TLS mode %q; varco plans only TLS mode Terminate", listener.Name, mode),
			})
		default:
			b.addFinding(Finding{
				Code:    diag.CodePlanUnsupportedKind,
				Ingress: sourceKey,
				Message: fmt.Sprintf("listener %q uses protocol %q; varco plans only HTTP and HTTPS listeners", listener.Name, listener.Protocol),
			})
		}
	}
	if len(listeners) > 0 && !supported {
		return
	}
	hosts := b.routeHosts(resource, listeners, sourceKey)
	if len(hosts) == 0 {
		return
	}
	b.gatewayHosts = append(b.gatewayHosts, hosts...)
	if tls {
		for _, host := range hosts {
			b.gatewayTLS[host.host] = true
		}
	}
	beforeCases := len(b.plan.Cases)
	beforeFindings := len(b.plan.Unsupported)
	for ruleIndex, rule := range resource.HTTPRoute.Rules {
		b.addHTTPRouteRule(sourceKey, ruleIndex, rule, hosts, tls)
	}
	if len(b.plan.Cases) == beforeCases && len(b.plan.Unsupported) == beforeFindings {
		b.addFinding(Finding{
			Code:    diag.CodePlanNoPath,
			Ingress: sourceKey,
			Message: "HTTPRoute has no plannable HTTP path",
		})
	}
}

// routeListeners resolves the parentRefs of a route against the Gateways of
// the input. A parentRef without a namespace lives in the route's namespace;
// sectionName and port select one listener. A parent that is not a core-group
// Gateway is reported, and when no parentRef matches at all the route is
// planned as plain HTTP with a warning, because the scheme is then unknown.
func (b *builder) routeListeners(resource *gateway.Resource, gateways map[string]*gateway.Gateway, sourceKey string) []gateway.Listener {
	var listeners []gateway.Listener
	for _, ref := range resource.HTTPRoute.ParentRefs {
		if (ref.Group != "" && ref.Group != gatewayAPIGroup) || (ref.Kind != "" && ref.Kind != gateway.KindGateway) {
			b.addFinding(Finding{
				Code:    diag.CodePlanUnsupportedKind,
				Ingress: sourceKey,
				Message: fmt.Sprintf("parentRef %q of group %q kind %q is not a core-group Gateway; varco plans only Gateway parents", ref.Name, ref.Group, ref.Kind),
			})
			continue
		}
		namespace := ref.Namespace
		if namespace == "" {
			namespace = resource.Namespace
		}
		parent, ok := gateways[gatewayKey(namespace, ref.Name)]
		if !ok {
			continue
		}
		for _, listener := range parent.Listeners {
			if ref.SectionName != "" && listener.Name != ref.SectionName {
				continue
			}
			if ref.Port != 0 && listener.Port != ref.Port {
				continue
			}
			listeners = append(listeners, listener)
		}
	}
	if len(listeners) == 0 {
		b.addWarning(Warning{
			Code:    diag.CodePlanUnsupportedKind,
			Ingress: sourceKey,
			Message: "no parentRef matches a Gateway listener in the input; the route is planned as plain HTTP without a redirect",
		})
	}
	return listeners
}

// gatewayKey mirrors gateway.Resource.Key for a parentRef identity.
func gatewayKey(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

// routeHosts resolves the hostnames of a route like rule hosts: a wildcard
// becomes varco-probe with a warning, an empty list falls back to the listener
// hostnames, then --default-host, then a VAR-PLAN-0005 finding.
func (b *builder) routeHosts(resource *gateway.Resource, listeners []gateway.Listener, sourceKey string) []resolvedRule {
	hostnames := resource.HTTPRoute.Hostnames
	if len(hostnames) == 0 {
		hostnames = listenerHostnames(listeners)
	}
	if len(hostnames) == 0 {
		if b.options.DefaultHost == "" {
			b.addFinding(Finding{
				Code:    diag.CodePlanRuleWithoutHost,
				Ingress: sourceKey,
				Message: "HTTPRoute declares no hostnames, no listener hostname applies and no --default-host was given; no case can be planned for it",
			})
			return nil
		}
		return []resolvedRule{{host: b.options.DefaultHost, ok: true}}
	}
	resolved := make([]resolvedRule, 0, len(hostnames))
	for _, hostname := range hostnames {
		if strings.HasPrefix(hostname, "*.") {
			substituted := wildcardProbeHost + strings.TrimPrefix(hostname, "*")
			resolved = append(resolved, resolvedRule{host: substituted, ok: true})
			b.addWarning(Warning{
				Code:    diag.CodePlanWildcardHost,
				Ingress: sourceKey,
				Message: fmt.Sprintf("wildcard hostname %q is planned as %q", hostname, substituted),
			})
			continue
		}
		resolved = append(resolved, resolvedRule{host: hostname, ok: true, concrete: true})
	}
	return resolved
}

// listenerHostnames returns the distinct non-empty listener hostnames in byte
// order, so the fallback host of a route never depends on the input order.
func listenerHostnames(listeners []gateway.Listener) []string {
	seen := make(map[string]bool)
	var hostnames []string
	for _, listener := range listeners {
		if listener.Hostname == "" || seen[listener.Hostname] {
			continue
		}
		seen[listener.Hostname] = true
		hostnames = append(hostnames, listener.Hostname)
	}
	sort.Strings(hostnames)
	return hostnames
}

// addHTTPRouteRule plans one rule for every resolved host. A rule carrying an
// unsupported filter or backend is reported and skipped whole: planning it
// without the filter would probe a route surface the manifest does not describe.
func (b *builder) addHTTPRouteRule(sourceKey string, ruleIndex int, rule gateway.Rule, hosts []resolvedRule, tls bool) {
	for _, host := range hosts {
		if ruleCatchAll(rule) {
			b.gatewayCatchAll[host.host] = true
		}
	}
	redirect, rewrite, ok := b.ruleFilters(sourceKey, ruleIndex, rule)
	if !ok || !b.ruleBackends(sourceKey, ruleIndex, rule) {
		return
	}
	matches := rule.Matches
	if len(matches) == 0 {
		matches = []gateway.Match{{Path: &gateway.PathMatch{Type: "PathPrefix", Value: "/"}}}
	}
	var shared []string
	if redirect {
		shared = append(shared, "requestRedirect answers the base request with a redirect; comparing status and Location is the probe")
	}
	if rewrite {
		shared = append(shared, "urlRewrite rewrites the upstream path; varco never computes the rewritten path")
	}
	for matchIndex, match := range matches {
		target, prefixLike, regex, notes, ok := b.prepareGatewayMatch(sourceKey, ruleIndex, matchIndex, match)
		if !ok {
			continue
		}
		requests := gatewayRequests(target, prefixLike, regex, rewrite)
		source := Source{Ingress: sourceKey, Rule: ruleIndex, Path: matchIndex}
		sharedNote := joinNotes(append(notes, shared...)...)
		for _, host := range hosts {
			b.emitGateway(host.host, tls, source, requests, sharedNote)
		}
	}
}

// ruleCatchAll reports whether a rule declares a PathPrefix "/" match, which
// matches every request on its host. A rule without matches defaults to it.
func ruleCatchAll(rule gateway.Rule) bool {
	if len(rule.Matches) == 0 {
		return true
	}
	for _, match := range rule.Matches {
		if match.Path == nil || match.Path.Type != "PathPrefix" {
			continue
		}
		if match.Path.Value == "" || match.Path.Value == "/" {
			return true
		}
	}
	return false
}

// ruleFilters reports the supported filters of a rule and whether every filter
// is supported. RequestRedirect and URLRewrite are planned as notes on the base
// request; every other filter is a VAR-PLAN-0012 finding (ADR 0015).
func (b *builder) ruleFilters(sourceKey string, ruleIndex int, rule gateway.Rule) (redirect, rewrite, ok bool) {
	ok = true
	for _, filter := range rule.Filters {
		switch {
		case filter.Type == "RequestRedirect" && filter.RequestRedirect != nil:
			redirect = true
		case filter.Type == "URLRewrite" && filter.URLRewrite != nil:
			rewrite = true
		default:
			ok = false
			b.addFinding(Finding{
				Code:    diag.CodePlanUnsupportedKind,
				Ingress: sourceKey,
				Message: fmt.Sprintf("filter %q of rule %d is not supported in v1; no case is planned for the rule", filter.Type, ruleIndex),
			})
		}
	}
	return redirect, rewrite, ok
}

// ruleBackends reports whether the backends of a rule carry traffic varco can
// probe. A per-backend filter is unsupported, and a rule whose every
// backendRef has an explicit weight 0 forwards no traffic (weight is a pointer:
// absent means the default weight, explicit 0 means none).
func (b *builder) ruleBackends(sourceKey string, ruleIndex int, rule gateway.Rule) bool {
	ok := true
	for _, ref := range rule.BackendRefs {
		for _, filter := range ref.Filters {
			ok = false
			b.addFinding(Finding{
				Code:    diag.CodePlanUnsupportedKind,
				Ingress: sourceKey,
				Message: fmt.Sprintf("backendRef %q of rule %d carries filter %q which is not supported in v1; no case is planned for the rule", ref.Name, ruleIndex, filter.Type),
			})
		}
	}
	if len(rule.BackendRefs) > 0 {
		noTraffic := true
		for _, ref := range rule.BackendRefs {
			if ref.Weight == nil || *ref.Weight != 0 {
				noTraffic = false
				break
			}
		}
		if noTraffic {
			ok = false
			b.addFinding(Finding{
				Code:    diag.CodePlanUnsupportedKind,
				Ingress: sourceKey,
				Message: fmt.Sprintf("every backendRef of rule %d has weight 0, so the rule forwards no traffic; no case is planned for it", ruleIndex),
			})
		}
	}
	return ok
}

// prepareGatewayMatch reduces one match to a request target. Only absent or GET
// methods, no header or query matches, and the three path match types are
// plannable in v1; everything else is a finding (ADR 0015).
func (b *builder) prepareGatewayMatch(sourceKey string, ruleIndex, matchIndex int, match gateway.Match) (target string, prefixLike, regex bool, notes []string, ok bool) {
	pathValue := ""
	if match.Path != nil {
		pathValue = match.Path.Value
	}
	unsupported := func(message string) {
		b.addFinding(Finding{
			Code:    diag.CodePlanUnsupportedKind,
			Ingress: sourceKey,
			Path:    pathValue,
			Message: fmt.Sprintf("rule %d match %d: %s", ruleIndex, matchIndex, message),
		})
	}
	if match.Method != "" && match.Method != MethodGet {
		unsupported(fmt.Sprintf("method %q is not supported in v1; only absent or GET methods are planned", match.Method))
		return "", false, false, nil, false
	}
	if len(match.Headers) > 0 {
		unsupported("header matches are not supported in v1: credential-bearing and reachability is unknown")
		return "", false, false, nil, false
	}
	if len(match.QueryParams) > 0 {
		unsupported("query parameter matches are not supported in v1: credential-bearing and reachability is unknown")
		return "", false, false, nil, false
	}
	pathType := "PathPrefix"
	if match.Path != nil && match.Path.Type != "" {
		pathType = match.Path.Type
	}
	if match.Path == nil {
		notes = append(notes, "an omitted path match is planned as PathPrefix /")
	}
	switch pathType {
	case "PathPrefix":
		prefixLike = true
	case "Exact":
	case "RegularExpression":
		sample, sampled := regexSample(pathValue)
		if !sampled {
			b.addFinding(Finding{
				Code:    diag.CodePlanRegexSample,
				Ingress: sourceKey,
				Path:    pathValue,
				Message: fmt.Sprintf("cannot derive a sample request path from regex %q; varco never guesses a matching path", pathValue),
			})
			return "", false, false, nil, false
		}
		regex = true
		if sample != pathValue {
			notes = append(notes, fmt.Sprintf("path %q is a regex and is sampled as %q", pathValue, sample))
		}
		pathValue = sample
	default:
		unsupported(fmt.Sprintf("path match type %q is not supported", pathType))
		return "", false, false, nil, false
	}
	if pathValue == "" {
		pathValue = "/"
		if match.Path != nil {
			notes = append(notes, "an omitted path value is planned as /")
		}
	}
	if !strings.HasPrefix(pathValue, "/") {
		b.addFinding(Finding{
			Code:    diag.CodePlanManifest,
			Ingress: sourceKey,
			Path:    pathValue,
			Message: fmt.Sprintf("path %q does not start with / and is not a valid request target", pathValue),
		})
		return "", false, false, nil, false
	}
	return pathValue, prefixLike, regex, notes, true
}

// gatewayRequests builds the generic case families of one match: base,
// trailing-slash, dot-segments and double-slash always; subpath and
// prefix-boundary for PathPrefix; subpath also for a URLRewrite filter. A
// sampled regex path gets no trailing-slash, subpath or prefix-boundary, and
// Gateway API matching never gets a case-flip: it is case-sensitive (ADR 0015).
func gatewayRequests(target string, prefixLike, regex, rewrite bool) []requested {
	requests := []requested{{family: FamilyBase, path: target, method: MethodGet}}
	if !regex {
		if alternate, ok := toggleTrailingSlash(target); ok {
			note := "declared with a trailing slash; probes the same path without it"
			if !strings.HasSuffix(target, "/") {
				note = "declared without a trailing slash; probes the same path with an extra slash"
			}
			requests = append(requests, requested{family: FamilyTrailingSlash, path: alternate, method: MethodGet, note: note})
		}
	}
	if prefixLike {
		requests = append(requests, requested{family: FamilySubpath, path: subpath(target), method: MethodGet})
		if target != "/" {
			requests = append(requests, requested{
				family: FamilyPrefixBoundary,
				path:   target + "varco",
				method: MethodGet,
				note:   "PathPrefix matches by path element, so /api must not match /apivarco (Kubernetes Gateway API semantics)",
			})
		}
	} else if rewrite {
		requests = append(requests, requested{family: FamilySubpath, path: subpath(target), method: MethodGet})
	}
	requests = append(requests,
		requested{family: FamilyDotSegments, path: dotSegments(target), method: MethodGet, note: "dot segments are resolved before matching (blog behavior 5)"},
		requested{family: FamilyDoubleSlash, path: doubleSlash(target), method: MethodGet, note: "repeated slashes are normalized or answered with 301 (blog behavior 5)"},
	)
	return requests
}

// emitGateway appends the cases of one match for one host, resolving scheme and
// SNI from the parent listeners, and adds the plain-HTTP redirect cases when a
// listener terminates TLS. It mirrors emit, but never consults the profile.
func (b *builder) emitGateway(host string, tls bool, source Source, requests []requested, shared string) {
	scheme, sni := SchemeHTTP, ""
	if tls {
		scheme, sni = SchemeHTTPS, host
	}
	for index, item := range requests {
		planned := b.appendCase(Case{
			Host:    host,
			SNI:     sni,
			Scheme:  scheme,
			Method:  item.method,
			Path:    item.path,
			Headers: item.headers,
			Family:  item.family,
			Source:  source,
			Note:    joinNotes(item.note, shared),
		})
		if index == 0 && planned {
			b.plannedPaths[host] = append(b.plannedPaths[host], item.path)
		}
	}
	if !tls {
		return
	}
	seen := make(map[string]bool, len(requests))
	for _, item := range requests {
		if item.method != MethodGet || seen[item.path] {
			continue
		}
		seen[item.path] = true
		b.appendCase(Case{
			Host:   host,
			Scheme: SchemeHTTP,
			Method: MethodGet,
			Path:   item.path,
			Family: FamilyHTTPRedirect,
			Source: source,
			Note:   "the parent Gateway listener terminates TLS, so varco plans the plain-HTTP redirect case",
		})
	}
}
