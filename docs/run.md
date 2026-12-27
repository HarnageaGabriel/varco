# varco run

`varco run` executes a probe plan against two endpoints, evaluates the observed
differences through a separate policy layer, and prints a verdict. The plan is
either the JSON produced by `varco plan --format json`, manifests planned
in-process with the same options `varco plan` takes, or Ingresses read from a
live cluster with `--from-cluster` (kubectl get only). Nothing but the two
endpoints you name is contacted.

The three layers — per-case outcome, aggregate verdict, exit code — are recorded
in [ADR 0007](adr/0007-verdict-model.md). Redaction of every sensitive value is
recorded in [ADR 0006](adr/0006-redaction.md). Probe safety is recorded in
[ADR 0003](adr/0003-probe-safety.md).

## Usage

```sh
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2
varco run -f ingress.yaml --ingress-class nginx --old 10.0.0.1 --new 10.0.0.2 --format json
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 --exceptions exceptions.yaml
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 \
  --old-http 10.0.0.1:30080 --new-http 10.0.0.2:30080   # kind / NodePort
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 --dry-run
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 --repeat 3 \
  --suggest-exceptions suggested-exceptions.yaml
varco run --from-cluster --old 10.0.0.1 --new 10.0.0.2
```

## Flags

| Flag | Meaning |
|---|---|
| `--plan FILE\|-` | plan JSON from `varco plan --format json`; `-` reads stdin. `schema_version` must be 1. |
| `-f <file\|directory\|->` | manifests to plan in-process (repeatable); mutually exclusive with `--plan`. |
| `--from-cluster` | read Ingresses and the controller ConfigMap with `kubectl get`; mutually exclusive with `--plan` and `-f`. |
| `--namespace NS` | read Ingresses from this namespace (with `--from-cluster`; default: all namespaces). |
| `--kube-context C` / `--kubeconfig F` / `--kube-timeout D` | select or bound kubectl access (with `--from-cluster`; `D` defaults to 30s). |
| `--controller-configmap NS/NAME` | controller ConfigMap to read with `--from-cluster` (`ingress-nginx/ingress-nginx-controller` by default; empty disables). |
| `--profile (nginx\|generic)` | planner profile for `-f`/`--from-cluster` input ([ADR 0008](adr/0008-planner-profiles.md)). Default `nginx`. |
| `--ingress-class NAME` | plan only Ingress resources of this class (with `-f`). |
| `--default-host HOST` | host for rules that declare none (with `-f`). |
| `--old IP` / `--new IP` | the two endpoints; port 80 for `http` cases, 443 for `https` cases. |
| `--old-http`, `--old-https`, `--new-http`, `--new-https` | per-scheme overrides that accept `IP:port` ([ADR 0004](adr/0004-endpoint-syntax.md)), for NodePort and `kind` setups. |
| `--exceptions FILE` | accepted-difference policy; see below. |
| `--format (table\|json\|markdown\|junit)` | output format. Default `table`. |
| `--output FILE` | write the report here instead of stdout. |
| `--rate R` | maximum requests per second across **both** endpoints. Default 5. |
| `--concurrency N` | cases probed in parallel. Default 4, allowed 1..64. |
| `--timeout D` | per-request timeout. Default 10s. |
| `--repeat N` | probe each endpoint N times per case (1..5). Default 1. Every repeat is a real request and counts against `--rate`. |
| `--body (2xx\|hash\|none)` | when the response body hash is compared. Default `2xx`. |
| `--max-requests N` | stop after N requests in total; `0` (the default) means unlimited. |
| `--family NAME` | run only cases of this family (repeatable). |
| `--exclude-path GLOB` | exclude cases whose request path matches this `path.Match` glob (repeatable). |
| `--dry-run` | print the requests a run would send and exit without probing. |
| `--suggest-exceptions FILE` | write an exceptions file for the fields observed unstable; never overwrites an existing file. |
| `--quiet` | disable the `[i/n]` progress lines on stderr. |
| `--show-sensitive` | print raw `Location` and error values instead of `REDACTED`; warns on stderr. |

Only the methods present in the plan are sent, and only `GET`, `HEAD` and
`OPTIONS` are allowed; any other method is refused with `VAR-RUN-0001`
(exit 2). Old and new are probed back to back for each case, repeated
`--repeat` times per endpoint, and one global rate limiter covers every request
to either endpoint (repeats included); cases are emitted in plan order
regardless of completion order.

For `https` cases the run also detects which TLS protocol versions each
endpoint accepts, and which ALPN protocol it negotiates: once per endpoint
address, port and SNI actually sent (an empty SNI stays empty; it does not fall
back to the host) it opens one handshake-only connection per version (`TLS1.0`
to `TLS1.3`) and one more handshake offering `h2` and `http/1.1`, without
sending an HTTP request or any application data. Each handshake counts as one
request against `--rate` and `--max-requests`; a case whose budget cannot cover
the unseen endpoint checks is skipped as `budget` like any other case. The extra
TLS 1.0/1.1 handshakes offer deprecated protocol versions to production
endpoints and can show up in IDS/WAF or server logs as weak-protocol probes or
alerts; they carry no application data and are made once per endpoint and SNI
per run. A version counts as not accepted only when the server answers the
ClientHello with a TLS refusal alert (`protocol_version`, `handshake_failure`,
`insufficient_security` or `illegal_parameter`); an endpoint that refuses every
version that way is a valid empty accepted set with a short refusal reason,
while a server that refuses an old version by closing the connection instead of
sending an alert makes the check inconclusive. Any other handshake failure
(timeout, reset or close, dial error, a non-TLS peer, another alert) also makes
that endpoint's check inconclusive and follows the one-sided or inconclusive
probe failure rules of [ADR 0013](adr/0013-one-sided-probe-failure.md)
(`VAR-CMP-0008` or `VAR-NET-0001`). The accepted sets are compared as
`tls.versions-accepted` under `VAR-CMP-0009`. The ALPN handshake records the
negotiated protocol (`h2`, `http/1.1`, or `none` when the server negotiates
none) and the two sides compare it as `alpn.negotiated` under `VAR-CMP-0010`;
it carries no application data, and a handshake failure makes that endpoint's
check inconclusive the same way. `varco diff` does not run this probe and
compares only the negotiated `tls.version`.

## Repeated observations

Unstable fields are a fact of real clusters: a header that carries a timestamp,
a rotating `Set-Cookie`, a status that depends on which replica answers.
`--repeat N` probes each endpoint N times per case (1 to 5; default 1), and every
one of those requests is a real request that the rate limiter counts.

A field that takes different values across the N observations of the *same*
endpoint is **unstable**. An unstable field never makes a case `DIFFERENT`:

- a difference on an unstable field is kept in the report as accepted, with the
  reason `unstable: differs between repeated observations of <old|new>` and the
  exception id `auto:unstable`;
- if `status` itself is unstable on either endpoint, the case is `INCONCLUSIVE`
  with the error `unstable status`, because no comparison is meaningful.

`--suggest-exceptions FILE` writes a valid exceptions file (version 1) with one
entry per `(host, field)` pair the run observed unstable, so the acceptance is
explicit and reviewable on the next run. Each entry uses the exact host as its
`match.host`, the reason `observed unstable across N observations`, and expires
30 days after the run date. varco never overwrites an existing file: if the file
already exists it exits 2.

## Body policy

`--body` decides when the response body hash is compared:

| Value | Behavior |
|---|---|
| `2xx` | the default: compare the body only when both statuses are equal and 2xx. |
| `hash` | always compare the body hash. |
| `none` | never compare the body hash. |

The default exists because a controller answers an unknown or unmatched route
with its own `404`/`5xx` page, and those pages differ between controllers by
design. Comparing them would report a difference that is not a routing
difference. The policy in force is always recorded in the report as
`body_policy`.

## Request budget and filters

- `--max-requests N` caps the total number of requests a run sends (`0`, the
  default, means unlimited). When the next case would push the run past the
  budget, that case and every later case are never probed: they are
  `INCONCLUSIVE` with the error `budget` and counted as skipped. For `https`
  cases the handshake-only TLS protocol version and ALPN probes count as
  requests too: each unseen `(endpoint, SNI actually sent)` pair costs five
  handshakes (`TLS1.0` to `TLS1.3` plus `ALPN`) in the case's budget. The
  reservation is conservative:
  the handshakes of a case count against `--max-requests` when the case is
  scheduled, even if an HTTP failure means they are never sent.
- `--family NAME` (repeatable) runs only cases of the named families.
- `--exclude-path GLOB` (repeatable) drops cases whose request path matches the
  glob, using `path.Match` semantics (`*` does not cross `/`, so use `/api` and
  `/api/*` to cover a route and its subpaths).

Filtered-out cases are not planned into the run at all; the report counts them
under `excluded`.

## Dry run

`--dry-run` makes no network connection. It prints one line per request the run
*would* send - `side scheme endpoint method host sni path`, with `-` for an
absent SNI - followed by a `TOTAL <n>` line, and exits 0. For `https` cases the
handshake-only TLS protocol version probes are listed as methods `TLS1.0` to
`TLS1.3` and the ALPN handshake as method `ALPN`, with path `-`, one per
handshake for each unseen `(endpoint, SNI actually sent)` check, and count in
`TOTAL` and the budget. It honors `--repeat`, `--family`,
`--exclude-path` and `--max-requests`, so a plan can be reviewed before
anything is contacted.

## Exceptions file

An exceptions file is versioned YAML. Every problem in it is `VAR-CFG-0002`
(exit 2): unknown keys, a missing or duplicate `id`, a missing `reason`, a bad
date, or an invalid glob. Its JSON Schema is
[exceptions.schema.json](schema/exceptions.schema.json). Add the
`yaml-language-server` comment to the top of the file for editor completion
and validation:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/HarnageaGabriel/varco/main/docs/schema/exceptions.schema.json
version: 1
exceptions:
  - id: server-header
    reason: "Envoy sets its own Server header"
```

```yaml
version: 1
exceptions:
  - id: server-header            # required, unique
    reason: "Envoy sets its own Server header"   # required
    expires: 2026-12-31          # optional date; after it passes the exception
                                 # is ignored and listed under expired_exceptions
    match:                       # all present fields must match; omitted = any
      host: "*.example.com"      # path.Match glob on the request host
      path: "/api/*"             # path.Match glob on the request path
      family: trailing-slash     # exact case family (docs/plan.md)
      case: 3f2a9c1b04de         # exact case id
      field: "header:Server"     # exact comparator field or a shorthand (below)
```

An accepted difference is never removed: it stays in the report marked
`accepted`, with the reason and the exception id.

When multiple exceptions match one difference, the first non-expired matching
exception in file order wins. Order therefore matters: put narrow exceptions
before broad ones. For example, with a `status` difference on
`api.example.com`, this file accepts it with `broad-host` because that entry is
first, even though `narrow-api` is more specific:

```yaml
version: 1
exceptions:
  - id: broad-host
    reason: 'all example hosts use the shared status policy'
    match:
      host: '*.example.com'
      field: status
  - id: narrow-api
    reason: 'api has a dedicated status policy'
    match:
      host: api.example.com
      field: status
```

The report shows `accepted (broad-host): all example hosts use the shared
status policy` for that difference. Put `narrow-api` first when its reason
should be reported instead. An expired exception does not match; its id is
listed in `expired_exceptions` (or `EXPIRED EXCEPTIONS` in the table), and the
next live matching exception can accept the difference.

### `match.field` reference

`field` matches the comparator's field name exactly, and these documented
shorthands map onto it:

| Shorthand | Comparator field |
|---|---|
| `status` | `status` |
| `location` | `header.location` |
| `cookie` / `set-cookie` | `header.set-cookie` (one difference covers every cookie) |
| `tls-version` | `tls.version` |
| `certificate` | `certificate.<field>` (any certificate field) |
| `header:<Name>` | `header.<lowercased name>` |

The full comparator field set is `status`, `header.location`,
`header.set-cookie`, `header.<response-header>` for the compared headers, the
trailer headers as `Trailer:<Name>`, `tls.version`, `tls.versions-accepted`,
`alpn.negotiated`, `certificate.<field>` (`subject`, `issuer`, `not_after`,
`fingerprint`, `dns_sans`, `chain`), `body`, and the
one-sided probe fields `probe.timeout` and `probe.handshake` (see
[ADR 0013](adr/0013-one-sided-probe-failure.md)). The probe fields,
`tls.versions-accepted` and `alpn.negotiated` have no shorthand: match them
exactly, for example `field: tls.versions-accepted`, `field: alpn.negotiated`
or `field: probe.timeout`.
`certificate.chain` covers the peer certificate chain in handshake order
(subject, issuer and SHA-256 fingerprint per certificate), so a changed
intermediate certificate is a difference even when the leaf fields are equal.
Self-signed certificates after the leaf (subject equals issuer) are skipped in
the comparison: clients ignore a server-sent trust anchor, so a root sent or
omitted is not reported. The capture keeps the full chain as sent, a
self-signed leaf is still compared, and the `...+N more` cut marker is never
dropped.

The compared response headers are `access-control-allow-credentials`,
`access-control-allow-headers`, `access-control-allow-methods`,
`access-control-allow-origin`, `access-control-expose-headers`,
`access-control-max-age`, `cache-control`, `content-encoding`,
`content-security-policy`, `cross-origin-embedder-policy`,
`cross-origin-opener-policy`, `cross-origin-resource-policy`,
`permissions-policy`, `referrer-policy`, `strict-transport-security`, `vary`,
`x-content-type-options` and `x-frame-options`. Each is reported as
`header.<name>` under `VAR-CMP-0003`, so `match.field: header:Vary` and
`match.field: header:Cache-Control` accept those differences
([ADR 0012](adr/0012-response-comparison-surface.md)).

## Report

`--format json` writes a versioned `RunReport` with ordered fields:

| Field | Meaning |
|---|---|
| `schema_version` | always `1`. |
| `verdict` | `EQUIVALENT`, `DIFFERENT` or `INCONCLUSIVE`. |
| `coverage` | `planned`, `executed`, `equivalent`, `different`, `inconclusive`, `skipped`. |
| `repeat` | the `--repeat` value this run used. |
| `body_policy` | the `--body` policy in force (`2xx`, `hash` or `none`). |
| `excluded` | cases removed by `--family`/`--exclude-path` before the run. |
| `unsupported_count`, `unsupported` | the plan's unsupported findings. |
| `warnings` | the plan warnings that qualify the cases; omitted when there are none. |
| `expired_exceptions` | ids of exceptions past their `expires` date. |
| `ignored_fields` | fields left out of every comparison, reported so nothing is invisible. |
| `cases` | one evaluation per case, in plan order: `case_id`, `outcome`, `differences`, `explanations` when present, `error`. |
| `redacted` | `true` unless `--show-sensitive`. |
| `run` | provenance of the run: `tool`, `started_at`, `plan_sha256`, `profile`, `repeat`, `body_policy`, `max_requests`, `rate`; see [Run provenance](#run-provenance). |

The `warnings` field is additive, like the report's other optional fields;
`schema_version` stays `1`.

### Run provenance

The additive `run` object records where the evidence comes from, so a report
can be attached to a change record and compared with a later run:

| Field | Meaning |
|---|---|
| `run.tool.version`, `run.tool.commit` | the varco build that produced the report (the values `varco version` prints). |
| `run.started_at` | when the run started, RFC 3339 in UTC, read from the injected clock. |
| `run.plan_sha256` | SHA-256 of the canonical plan document that was executed: the exact bytes `varco plan --format json` writes for that plan (64 lowercase hex characters). |
| `run.profile` | the planner profile of the executed plan, as used. |
| `run.repeat` | the `--repeat` value this run used. |
| `run.body_policy` | the `--body` policy in force (`2xx`, `hash` or `none`). |
| `run.max_requests` | the `--max-requests` budget in force (`0` means unlimited). |
| `run.rate` | the `--rate` limit in force, in requests per second. |

`run` records no endpoint address, credential, header value or any other input
value ([ADR 0006](adr/0006-redaction.md)). `run.started_at` is the only
non-deterministic field of a report and is excluded from any byte-for-byte
comparison of reports: drop the `run` object before diffing two reports. The
object is additive; `schema_version` stays `1`.

The JSON report is published as a JSON Schema:
[run-report.schema.json](schema/run-report.schema.json). It names every field,
its type and the closed lists of outcomes, verdicts and body policies, so any
standard JSON Schema validator can check a report. The envelope accepts an
unknown top-level field, because a new top-level field is an additive change
that keeps `schema_version` at `1`; see [docs/schema](schema/) for the
compatibility promise.

`--format table` prints a `TOOL` line with the tool version and a `PLAN` line
with the plan digest shortened to its first 12 hex characters, then a summary
block (verdict, coverage, body policy, repeat, excluded, unsupported count,
expired exceptions, ignored fields), plus a
`WARNINGS` section when the plan has warnings, followed by one row per
reportable case and its differences. Each row carries the case `ID`,
`HOST`, `METHOD`, `PATH` and `FAMILY` beside the outcome, so a difference is
attributable without opening the plan JSON. A `body` value in the table is
shortened to `sha256=<first 12 hex> size=<n>`; the JSON report keeps the full
value. A case is reportable when it is not `EQUIVALENT` or when policy accepted
all of its differences; accepted rows are marked
`accepted (<exception id>): <reason>`.

After a `DIFFERENT` case's difference rows, the table prints one indented line
per explanation in the form `why: <summary>  fix: <fix>  see: <source>`. JSON
uses the additive `explanations` array on that case, with `schema_version`
unchanged.

`--format markdown` writes a short GitHub-flavoured Markdown summary: a
`## varco: <VERDICT>` heading, a coverage table (`planned`, `executed`,
`equivalent`, `different`, `inconclusive`, `skipped`), a table of the
non-equivalent cases (`host`, `method`, `path`, `family`, `field`, `old`, `new`
and the accepted exception id) capped at 50 rows, then `and N more cases; see
the JSON report.`, the plan warnings and unsupported findings as bullets, and a
trailing `varco <version>` line. Every remote value is redacted and
control-escaped like the table output, then shown as an inline code span (with
bidi and zero-width characters shown as literal `\uXXXX` escapes and pipes
escaped inside table cells), so a hostile server or manifest cannot inject
table cells, links, images, autolinks, mentions, issue references, math, emoji
or HTML into a job summary.

For GitHub Actions, write the report to a file and append it to
`$GITHUB_STEP_SUMMARY`:

```yaml
      - name: Write the Markdown job summary
        if: always()
        run: |
          code=0
          varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 \
            --format markdown --output report.md || code=$?
          cat report.md >> "$GITHUB_STEP_SUMMARY"
          exit "$code"
```

`varco run` exits `1` on `DIFFERENT`, so `|| code=$?` lets the summary step run
and the final `exit "$code"` still fails the job on a non-`EQUIVALENT` verdict.

`--format junit` writes the Jenkins/Ant JUnit XML flavour: a
`<?xml version="1.0" encoding="UTF-8"?>` declaration, a `<testsuites name="varco">`
root, one `<testsuite>` per host sorted by host name, and one `<testcase>` per
case with `classname` set to the host and `name` set to `METHOD path [family]`.
`time="0"` is fixed and no timestamp or hostname is written, so the output is
deterministic. An `EQUIVALENT` case is a bare testcase; a `DIFFERENT` case
carries a `<failure type="DIFFERENT">` listing each unaccepted difference (code,
field, old, new); an `INCONCLUSIVE` case carries an
`<error type="INCONCLUSIVE">` with its reason, while cases skipped by a
cancellation or the request budget (`cancelled`, `budget`) carry
`<skipped message="..."/>`. Accepted differences are listed in `<system-out>`
with their exception id and reason and do not fail the case. Plan findings and
warnings are not test cases and are omitted. Every value is redacted and
control-escaped like the table output, then XML-escaped (`<`, `&` and invisible
control bytes as visible `\xNN` text), and `message` attributes are capped at
200 runes. Suite `name`, testcase `classname` and testcase `name` are capped at
512 runes; duplicate testcase names within a suite get ` (<case id>)` appended,
with `#2`, `#3` for repeated ids, and suites group by the escaped host text.
Each difference `old`/`new` value in a failure or `system-out` body is capped at
2048 runes with `... (truncated N runes)` appended. A run with zero cases writes a valid document with `tests="0"` and
no `<testsuite>`. `varco run` still exits `1` on `DIFFERENT` and `3` on
`INCONCLUSIVE`, so publish the report before failing the step:

GitLab CI:

```yaml
varco:
  script:
    - |
      code=0
      varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 \
        --format junit --output report.xml || code=$?
      exit "$code"
  artifacts:
    when: always
    reports:
      junit: report.xml
```

Jenkins:

```groovy
pipeline {
  agent any
  stages {
    stage('varco') {
      steps {
        script {
          def code = sh(returnStatus: true, script: 'varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 --format junit --output report.xml')
          junit allowEmptyResults: true, testResults: 'report.xml'
          if (code != 0) { error "varco exited ${code}" }
        }
      }
    }
  }
}
```

Skipped cases (a cancelled run, or one dropped by `--max-requests`) are
`INCONCLUSIVE` with the error `cancelled` or `budget`. Both endpoints are always
probed for a case, even when the first one fails. When exactly one endpoint
answers and the other fails with a timeout or a TLS handshake error, the case is
`DIFFERENT` with `VAR-CMP-0008` and a `probe.timeout` or `probe.handshake`
difference ([ADR 0013](adr/0013-one-sided-probe-failure.md)). With `--repeat`
greater than 1, the failing side must have produced no successful observation at
all while the other side answered every repeat; a side that answered an earlier
repeat and then failed stays `INCONCLUSIVE` with `VAR-NET-0001`. Two failed
sides, or any other probe error, stay `INCONCLUSIVE` with `VAR-NET-0001`. The
answering side's repeats are checked for instability like any other case: an
unstable status makes the case `INCONCLUSIVE` with `unstable status`, while
other unstable fields are reported without changing the one-sided verdict.

### Coverage

`EQUIVALENT` means equivalent on the covered cases. `planned` is the number of
cases, `skipped` the cases a cancellation never ran, and
`executed = planned - skipped`. Every report states what was not covered.
A run that executed no cases observed nothing: with `executed=0` (an empty
plan, or every case skipped or excluded) the verdict is `INCONCLUSIVE` and the
exit code is 3, never `EQUIVALENT`.

### Explanations

Explanations are deterministic and ordered; each applies only to a `DIFFERENT`
case whose family and differing fields match the trigger.

| Rule id | Trigger | Source |
|---|---|---|
| `nginx-regex-case-insensitive` | `case-flip` with a `status` difference. ingress-nginx matches `use-regex`/`rewrite-target` paths case-insensitively while Gateway API matching is case-sensitive. | [Before you migrate](https://kubernetes.io/blog/2026/02/27/ingress-nginx-before-you-migrate), behaviors 1–3 |
| `nginx-regex-prefix-host-wide` | `prefix-boundary` or `subpath` with a `status` difference on a host with regex scope. ingress-nginx regex paths are prefix matches and `use-regex` is host-wide. | [Before you migrate](https://kubernetes.io/blog/2026/02/27/ingress-nginx-before-you-migrate), behaviors 1–2 |
| `nginx-trailing-slash-redirect` | `trailing-slash` with a `status` difference where the old status is `301`; ingress-nginx redirects a missing trailing slash. | [Before you migrate](https://kubernetes.io/blog/2026/02/27/ingress-nginx-before-you-migrate), behavior 4 |
| `nginx-url-normalization` | `dot-segments` or `double-slash` with a `status` or `header.location` difference; ingress-nginx normalizes dot-segments and repeated slashes before matching. VERIFY the new controller's Envoy Gateway ClientTrafficPolicy path-settings name. | [Before you migrate](https://kubernetes.io/blog/2026/02/27/ingress-nginx-before-you-migrate), behavior 5 |
| `ingress2gateway-rewrite-target` | `rewrite` with a `body` difference; `rewrite-target` may translate differently and capture groups are not supported by ingress2gateway. | [ingress2gateway ingress-nginx provider notes](https://github.com/kubernetes-sigs/ingress2gateway/blob/main/pkg/i2gw/providers/ingressnginx/README.md) |
| `nginx-http-redirect` | VERIFY: `http-redirect` with a `status` difference; configure an explicit HTTP-to-HTTPS redirect with the same code. VERIFY the ingress-nginx default status code (308 vs 301). | [ingress-nginx ConfigMap](https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/configmap/) |
| `nginx-redirect-annotation` | `redirect-annotation` with a `header.location` difference or an old `status` of `301`/`302`; `permanent-redirect` and `temporal-redirect` answer with a redirect the translated configuration does not reproduce. | [ingress-nginx annotations](https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/annotations/) |
| `nginx-app-root` | `app-root` with a `header.location` difference; the `app-root` annotation redirects the request to the application root path. | [ingress-nginx annotations](https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/annotations/) |
| `nginx-default-backend` | VERIFY: `default-backend` with a `status`, `body` or certificate difference; decide the new catch-all backend and certificate. | [ingress-nginx CLI arguments](https://kubernetes.github.io/ingress-nginx/user-guide/cli-arguments/) |
| `ingress-nginx-cors-defaults` | VERIFY: `cors-preflight` or `cors-actual` with a `header.access-control-*` difference; configure allowed origins, methods, headers and max-age explicitly. | [ingress-nginx annotations](https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/annotations/) |

## Exit codes

`0` when the verdict is `EQUIVALENT`, `1` for `DIFFERENT`, `3` for
`INCONCLUSIVE`, `2` for usage or configuration errors, `4` for internal errors.
A proven difference outranks missing data: `1` wins over `3`. A run that
executed zero cases is `INCONCLUSIVE` (exit 3), never `EQUIVALENT`. See
[exit-codes.md](exit-codes.md).

## Examples

```sh
# Execute a plan against a staging pair and fail CI on any unaccepted difference.
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 --format json > report.json

# Accept a known Server header difference for one host family.
cat > exceptions.yaml <<'YAML'
version: 1
exceptions:
  - id: server-header
    reason: "Envoy sets its own Server header"
    match:
      family: trailing-slash
      field: "header:Server"
YAML
varco run --plan plan.json --old 10.0.0.1 --new 10.0.0.2 --exceptions exceptions.yaml
```

## Determinism

Same input, same output: cases are emitted in plan order regardless of
completion order, no map iteration reaches the output, and the clock is injected
(used to expire exceptions and to record `run.started_at`, the only
non-deterministic report field). No AI is in the main path.
