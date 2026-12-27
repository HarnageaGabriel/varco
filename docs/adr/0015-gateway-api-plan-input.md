# ADR 0015: Gateway API resources as plan input

## Status

Accepted (2026-12-13)

## Context

VERIFY: `ingress2gateway` converts ingress-nginx Ingresses into Gateway API
resources, commonly a `Gateway` plus one or more `HTTPRoutes` (and a
`ReferenceGrant` for cross-namespace backends). To verify such a migration varco
must plan probes from the converted output as well as from the original
Ingresses, otherwise the converted routing surface is never exercised.

Today the plan input path accepts only Ingress. `runPlan` and its
`expandInputs`/`parseInputs`/`parseInput` helpers
([`internal/cli/plan.go`](../../internal/cli/plan.go)) decode manifests through
`ingress.Parse` ([`internal/ingress/ingress.go`](../../internal/ingress/ingress.go)).
`parseRoot` ignores every kind other than `Ingress` and `List`, and rejects an
Ingress whose `apiVersion` is not `networking.k8s.io/v1` with `VAR-PLAN-0003`.
The same parse limits apply to every manifest: an 8 MiB cap (`MaxInputBytes`),
document depth 64 (`maxDocumentDepth`), and 100000 nodes (`maxDocumentNodes`),
enforced before typed decoding by the explicit-stack `validateDocument`
([`internal/ingress/ingress.go`](../../internal/ingress/ingress.go)).

The plan model assumes a single source. `caseID` hashes `Source` and `Note`
together with the request shape
([`internal/plan/plan.go`](../../internal/plan/plan.go), `caseID`), so the same
request produced by two resources becomes two cases. `Source.Ingress` is a free
string and the plan schema types `source.ingress` as a string with
`additionalProperties: true`
([`docs/schema/plan.schema.json`](../../docs/schema/plan.schema.json)), so a
value such as `HTTPRoute ns/name` fits without a schema change. The case
`family` enum is closed
([`docs/schema/plan.schema.json`](../../docs/schema/plan.schema.json)).

The old side stays the reference: varco verifies equivalence against what the
Ingresses describe and never validates the conversion itself
([`README.md`](../../README.md), "Verify, never translate."; manifest translation
"stays with ingress2gateway"; see also
[`docs/limitations.md`](../limitations.md)). Gateway API path matching is
case-sensitive, while ingress-nginx regex matching may not be, so a case flip is
not a portable probe ([`internal/explain/explain.go`](../../internal/explain/explain.go)).
The repository already knows that ingress2gateway translates annotations
([`README.md`](../../README.md)) and does not support `rewrite-target` capture
groups ([`docs/run.md`](../run.md), `explain.go`).
There are no Gateway or HTTPRoute fixtures in `testdata` yet, so the exact
emitted kinds and their CLI invocation must be verified from real
`ingress2gateway` output before golden tests are written.

The only dependency is `go.yaml.in/yaml/v3`
([`go.mod`](../../go.mod)); parsers use hand-rolled raw structs
([`internal/ingress/ingress.go`](../../internal/ingress/ingress.go), `raw*`
types) and are fuzzed ([`CONVENTIONS.md`](../../CONVENTIONS.md)). The plan and
ingress packages have a 90% coverage floor
([`.github/workflows/ci.yml`](../../.github/workflows/ci.yml)). The next free
diagnostic code is `VAR-PLAN-0012` after `VAR-PLAN-0011`
([`internal/diag/diag.go`](../../internal/diag/diag.go)).

## Decision

**Gateway API output is a second route source feeding the same generic case
core.** It is not a nginx-behavior planner and not a conversion validator. Old
behavior is already described by the original Ingresses and their annotations;
deriving it backwards from an `HTTPRoute` would be translation, which varco
does not do. Only the portable families the `generic` profile emits are
generated ([`docs/plan.md`](../plan.md), [ADR 0005](0005-plan-case-families.md)):
`base`, `subpath`, `prefix-boundary`, `trailing-slash`, `dot-segments`,
`double-slash`, `http-redirect`, `default-backend`, `unmatched-route`, `head`,
`host-variant`, and `websocket-handshake`.

Nothing is guessed per field. The policy is:

| Gateway API field | Planned behavior |
|---|---|
| `hostnames` | Planned like rule hosts: a wildcard becomes `varco-probe` with `VAR-PLAN-0004`; an empty list uses the `Gateway` listener hostname, else `--default-host`, else `VAR-PLAN-0005`. |
| `PathPrefix` | `base`, `subpath`, `prefix-boundary`, `trailing-slash`, `dot-segments`, and `double-slash`, the same families an Ingress `Prefix` gets, using Kubernetes element-wise prefix semantics ([`internal/plan/generate.go`](../../internal/plan/generate.go)). |
| `Exact` | `base`, `trailing-slash`, `dot-segments`, and `double-slash`; no case flip (case-sensitive matching) and no subpath or prefix-boundary. |
| `RegularExpression` | Reuse the regex sampler; it moved out of the `nginx` profile into the shared case core (`internal/plan/generate.go`, `regexSample`) so both profiles call it. If it cannot derive one literal path, `VAR-PLAN-0002`; no case flip. |
| `method` | Absent or `GET` plans; any other method is an unsupported finding in v1. This is stricter than [ADR 0003](0003-probe-safety.md), which also allows `HEAD` and `OPTIONS` by default. |
| Header and query matches | Unsupported finding in v1: credential-bearing and reachability is unknown. |
| `RequestRedirect` | Base `GET` plus a note; comparing status and `Location` is the probe. No new family. |
| `URLRewrite` | Base plus `subpath` plus a note; the rewritten path is never computed. No `rewrite` family, which stays annotation-sourced. |
| Other filters, non-HTTP(S) listeners, other kinds | `VAR-PLAN-0012` findings. |
| Non-`v1` (for example `v1beta1`) | Rejected with `VAR-PLAN-0003`, matching Ingress. |
| `Gateway` | HTTP/HTTPS listeners with TLS `Terminate` set scheme, SNI, and any HTTP redirect only through `parentRefs`. |

**Mechanics.** Add a pure `internal/gateway` package that decodes the raw
`Gateway` and `HTTPRoute` structs and reuses the same bounds as Ingress. The
`validateDocument` limits move behind an exported `ingress.ValidateDocument` so
the new parser and the Ingress parser enforce one set of limits instead of
duplicating them. `plan.Options` carries the decoded routes, and the generic
case core runs them regardless of `--profile`.

**Cross-source dedup.** A case is deduplicated only between an Ingress-derived
and an HTTPRoute-derived case of the same request shape: host, SNI, scheme,
method, path, headers, and family. When the two produce the same shape, the
Ingress case is kept and the HTTPRoute case is dropped; a note the dropped case
carried (for example from `RequestRedirect` or `URLRewrite`) is lost by design.
Cases from two Ingresses, or from two HTTPRoutes, are not merged: they keep
their distinct `caseID`, which still hashes `Source` and `Note`, exactly as
today. This keeps the original Ingress as the single reference for an
equivalent request.

**Ingress-only plans stay byte-identical.** With no Gateway or HTTPRoute input
the emitted plan is unchanged, including case IDs order and content; existing
goldens must pass without edits.

**CLI and dependencies.** The existing `-f` input flag dispatches both kinds for
`plan` and `run`; there is no new flag. No new dependency is added: the parser
uses the same `go.yaml.in/yaml/v3` raw-struct pattern and is fuzzed with goldens
captured from real `ingress2gateway` output. No schema enum or family changes.
A new `docs/ingress2gateway.md` guide tells operators to plan from both the
original Ingresses and the converted output; varco verifies equivalence and
never validates the conversion.

**Out of scope for v1.** Gateway API discovery through `--from-cluster` is not
added; input stays file-based.

**Open verification.** The exact kinds `ingress2gateway` emits (commonly
`Gateway` and `HTTPRoute`, plus `ReferenceGrant` for cross-namespace backends),
its CLI invocation, and its output format are recorded as `VERIFY` and confirmed
against real output before golden fixtures are committed.

## Consequences

- A migration can be planned from the converted Gateway API output, and the
  combined plan adds cases only where translation changed the route surface.
- Running with Ingress input alone is unaffected: the output is byte-identical
  to before.
- Unsupported Gateway API constructs surface as `VAR-PLAN-0012` warnings instead
  of silently producing misleading probes.
- varco still does not validate the conversion; it only compares behavior
  between the two endpoints. Annotation-driven and rewrite semantics remain
  described by the Ingress side.
- The shared `ingress.ValidateDocument` keeps one set of input limits for both
  parsers, and no dependency, flag, or schema enum is added.
- Until real `ingress2gateway` output is captured, the emitted-kinds assumptions
  and golden fixtures remain unverified.

## Sources

- GitHub issue #123, `task: record ADR for Gateway API plan input`.
- Investigation of 2026-12-13.

## Addendum (2026-12-26)

The open verification above is closed against `ingress2gateway` v1.2.0
(released 2026-07-07), invoked from a local file with no cluster:

```sh
ingress2gateway print --providers=ingress-nginx --input-file=./ingress.yaml > gateway.yaml
```

Output is multi-document YAML on stdout with warnings and errors as coloured
text on stderr; `--input-file` is repeatable and takes files, not directories,
`-o yaml|json` picks the format, and `--ingress-nginx-ingress-class` defaults to
`nginx`. With the `ingress-nginx` provider the emitted kinds are `Gateway`
(named after the ingress class, one listener per host and scheme),
`HTTPRoute`, `GRPCRoute` (backend-protocol GRPC), `TLSRoute` (ssl-passthrough)
and `BackendTLSPolicy` (proxy-ssl-\*), all `gateway.networking.k8s.io/v1`. No
`ReferenceGrant` is emitted by this provider. varco plans `Gateway` and
`HTTPRoute`; the other kinds are reported as `VAR-PLAN-0012`. Annotations are
not copied, and a wildcard host made the tool exit 1 with no output in
`testdata/plan/wildcard-unsupported.yaml`.

Real captured output, unedited, is committed under
`internal/gateway/testdata/i2g-*.yaml` (class-filter, app-root-redirect,
rewrite-cors, multi-regex-host) with goldens. On those fixtures the combined
Ingress + converted plan is identical to the Ingress-only plan for
class-filter and app-root-redirect (61 and 19 cases). For the two fixtures with
regex paths it has more cases (rewrite-cors 23 against 21, multi-regex-host 62
against 50): the exact paths of the converted routes, which the Ingress plan
does not emit for regex paths. Issues #143 and #144 plan the `CORS` filter and
the `(?i)` and trailing `.*` regex paths that first produced `VAR-PLAN-0012`
and `VAR-PLAN-0002`. From the converted output alone the plan then carries no
finding on the captured fixtures; an `HTTPRoute` without hostnames still needs
`--default-host` (`VAR-PLAN-0005`, seen on a converted hostless Ingress, not
committed). The guide in
[`docs/ingress2gateway.md`](../ingress2gateway.md) records the flow.

Real `ingress2gateway` v1.2.0 output for an Ingress with `enable-cors` carries
a rule filter of `type: CORS`, which does not change which paths match. The
planner now plans a rule whose only unsupported filter is `CORS` exactly like
a rule without it (every family of its matches), adding a note that the CORS
response headers are compared by the probe, not derived from the filter. A
rule with `CORS` plus any other unsupported filter is still skipped with a
`VAR-PLAN-0012` finding. The filter payload stays uncaptured in
`internal/gateway`; `Filter.Type` is kept verbatim.
