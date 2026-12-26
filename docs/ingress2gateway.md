# ingress2gateway + varco

`ingress2gateway` converts ingress-nginx Ingresses into Gateway API resources.
varco verifies that the new controller answers like the old one. Plan from both
the original Ingresses and the converted output: varco verifies equivalence
against what the Ingresses describe and never validates the conversion, and the
translation stays with `ingress2gateway` ([ADR 0015](adr/0015-gateway-api-plan-input.md)).

## What ingress2gateway emits

Verified against `ingress2gateway` v1.2.0 (released 2026-07-07) and captured in
the fixtures under `internal/gateway/testdata/`:

- `internal/gateway/testdata/i2g-class-filter.yaml`
- `internal/gateway/testdata/i2g-app-root-redirect.yaml`
- `internal/gateway/testdata/i2g-rewrite-cors.yaml`
- `internal/gateway/testdata/i2g-multi-regex-host.yaml`

Captured 2026-12-26 with the release binary:

```sh
ingress2gateway print --providers=ingress-nginx --input-file=./ingress.yaml > gateway.yaml
```

With the `ingress-nginx` provider and the standard emitter the output is
multi-document YAML on stdout, all `gateway.networking.k8s.io/v1`: a `Gateway`
named after the ingress class with one listener per host and scheme, one or
more `HTTPRoute`s, plus `GRPCRoute` (backend-protocol GRPC), `TLSRoute`
(ssl-passthrough) and `BackendTLSPolicy` (proxy-ssl-\\*). No `ReferenceGrant`
is emitted for ingress-nginx. Warnings and errors are coloured text on stderr
(for example `WARN` for an unsupported annotation such as
`nginx.ingress.kubernetes.io/auth-type`).

Other flags of the command: `--input-file` is repeatable and takes files, not
directories; `-o yaml|json` picks the format; `--namespace` and `-A` narrow or
widen the read; `--ingress-nginx-ingress-class` defaults to `nginx`. Install
with `brew install ingress2gateway`,
`go install github.com/kubernetes-sigs/ingress2gateway@v1.2.0`, or a release
binary from the
[ingress2gateway repository](https://github.com/kubernetes-sigs/ingress2gateway).

A host with a wildcard made the tool exit 1 with no output in the sample
`testdata/plan/wildcard-unsupported.yaml`, so convert wildcard hosts separately
or check the exit status before planning.

## Flow

```sh
ingress2gateway print --providers=ingress-nginx --input-file=./ingress.yaml > gateway.yaml
varco plan -f ingress.yaml -f gateway.yaml
varco run -f ingress.yaml -f gateway.yaml --old 192.0.2.10 --new 192.0.2.20
```

Replace `192.0.2.10` (the ingress-nginx address) and `192.0.2.20` (the Gateway
address) with the real endpoints; the cookbook uses the same documentation
range. If a controller answers on a NodePort, add `--old-http`, `--old-https`,
`--new-http` and `--new-https`. All flags are in [usage.md](usage.md) and
[run.md](run.md).

The result is a plan that keeps the Ingress as the reference of every
equivalent request. On the captured fixtures the combined plan for
`class-filter` and `app-root-redirect` is identical to the plan of the Ingress
alone (61 and 19 cases): nothing lost, nothing duplicated. For the two
fixtures with regex paths the combined plan has more cases than the Ingress
alone: `rewrite-cors` 23 against 21 and `multi-regex-host` 62 against 50. The
extra cases are the exact paths of the converted routes (the `base`,
`double-slash` and `dot-segments` families), which the plan does not emit for
the Ingress regex paths. Nothing from the Ingress is lost, and varco sends
those extra requests to both controllers like any other case.

Planning from the converted output alone gives 19 cases for
`app-root-redirect`, 25 for `class-filter`, 13 for `rewrite-cors` and 44 for
`multi-regex-host`, with no finding. The regex paths ingress2gateway writes,
such as `(?i)/api/v1/items(/\|$)(.*).*`, are sampled; a regex varco cannot
sample is reported as `VAR-PLAN-0002`. An `HTTPRoute` without hostnames needs
`--default-host` (`VAR-PLAN-0005`); no captured fixture shows it.

## What varco covers and what it does not

Annotations are not copied into the Gateway API output. The plan deduplicates
exactly the equivalent request shapes, so:

- behavior that the Ingress annotations carry and the HTTPRoute retains (for
  example redirects and rewrites) is covered once, by the Ingress case;
- route shapes that translation adds without an Ingress annotation are planned
  from the HTTPRoute, so the converted routing surface is exercised too.

varco reports what it cannot plan as findings, not errors: `varco plan` exits 0
even with findings, because the findings are part of the output. Read the
`UNSUPPORTED` section as your manual checklist; the codes are documented in
[plan.md](plan.md).

Not covered here, and reported instead:

- `GRPCRoute`, `TLSRoute`, `BackendTLSPolicy` and other kinds varco does not
  plan: skipped with a `VAR-PLAN-0012` warning.
- header, query and non-GET method matches: `VAR-PLAN-0012` findings.
- filters other than `RequestRedirect`, `URLRewrite` and `CORS`:
  `VAR-PLAN-0012` findings, and the rule is skipped. A rule with a `CORS`
  filter is planned like one without it; its response headers are compared by
  the probe.
- Gateway API discovery through `--from-cluster`: not added; input stays
  file-based.

The full list of what a verdict does and does not cover is in
[limitations.md](limitations.md). For a complete rehearsal sequence, see the
[cookbook](cookbook.md).
