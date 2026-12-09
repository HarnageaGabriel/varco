# ADR 0012: Response header comparison surface

## Status

Accepted (2026-12-09)

## Context

The comparator looks at a fixed set of response headers
([`internal/compare/compare.go`](../../internal/compare/compare.go),
`comparedHeaders`). `Vary` and `Cache-Control` were not in it, so a new
controller that stopped sending `Vary: Origin`, or that changed a
`Cache-Control` directive, compared as `EQUIVALENT`. A real cache regression
was invisible: the verdict said the endpoints were equivalent when one of them
would cache a response the other would not. The silent-failure investigation of
2026-12-09 (roadmap item 1) found this, and GitHub issue #108 asks for a
dropped or changed cache header to be a reported difference.

Every header in the set is an observable behavior that a controller can change
during a migration. Adding a header enlarges the comparison, so each one needs
a reason to be in, not only a reason to be out.

## Decision

**`Vary` and `Cache-Control` are compared by default.** They join the existing
security and CORS headers and are reported as `header.vary` and
`header.cache-control` under `VAR-CMP-0003`. The rules are the same as for the
other compared headers ([RFC 9110](https://www.rfc-editor.org/rfc/rfc9110)):
an absent header differs from a present one, equal values produce no
difference, and a differing value is a difference. `match.field:
header:Vary` and `match.field: header:Cache-Control` accept them through the
existing `header:<Name>` shorthand
([run.md](../run.md), `match.field` reference).

**`etag`, `expires` and `content-type` stay out of the default set.**

- `etag` is an opaque validator that changes with every content generation and
  often per replica or per compression. Two endpoints serving the same body can
  legitimately return different tags, so comparing it would report noise and,
  in practice, an unstable field rather than a migration difference.
- `expires` is an absolute timestamp. It differs on every response by
  construction, so it can never be compared for equality and would only ever
  show up as unstable.
- `content-type` describes the body format, which the body hash already
  covers. A controller that fills in a default charset or media type is not a
  routing regression, and treating it as one would add noise to a verdict.

This keeps the default set on the behaviors a migration changes: security
policy, CORS, and now caching.

## Consequences

- A dropped or changed `Vary`/`Cache-Control` is a `VAR-CMP-0003` difference
  and reaches the table, the JSON report, and `match.field: header:<Name>`
  exceptions like any other compared header.
- The compared set is documented in [run.md](../run.md) and
  [limitations.md](../limitations.md); an operator can see exactly what a
  verdict covers.
- The set stays fixed and deterministic. Adding another header to it, or moving
  one of `etag`, `expires` or `content-type` in, is a new decision recorded as
  an ADR rather than a silent edit.

## Sources

- GitHub issue #108, `task: compare Vary and Cache-Control response headers`.
- Silent-failure investigation of 2026-12-09, roadmap item 1.
- [RFC 9110](https://www.rfc-editor.org/rfc/rfc9110), section 5.3 (field
  order) and section 12.5.3 (`Vary`).
