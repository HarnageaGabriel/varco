# ADR 0014: HTTP upgrade probes

## Status

Accepted (2026-12-09)

## Context

Some routing behavior only shows up in the upgrade handshake, not in a normal
request. A WebSocket endpoint answers a plain request differently from an
upgrade request, and a proxy or controller may forward one and break the other.
Before this decision varco could not observe that difference: `buildRequest`
always wrote `Connection: close`
([`internal/probe/probe.go`](../../internal/probe/probe.go), `buildRequest`),
and `ForbiddenHeader` refused a caller-supplied `Connection` header
([`internal/probe/probe.go`](../../internal/probe/probe.go), `ForbiddenHeader`),
so an upgrade handshake could never be sent. `readResponse` already accepted
`101 Switching Protocols`
([`internal/probe/probe.go`](../../internal/probe/probe.go), `readResponse`),
but `capture` had no explicit rule for it: the body read only returned because
net/http gives 1xx responses a `NoBody`. Skipping that read for a 101 is
defensive and makes the no-body, no-frame, close-at-once contract explicit in
varco's own code instead of relying on that net/http detail.

## Decision

**One upgrade shape.** A request may carry exactly `Connection: Upgrade`
together with an `Upgrade` header. `buildRequest` then writes
`Connection: Upgrade` instead of `Connection: close`. A `Connection` header
with any other value, more than one value, or without an accompanying `Upgrade`
header is refused with the same invalid-flag diagnostic as before. The
`Connection` header is still forbidden to the CLI `--header` path through
`ForbiddenHeader`; only the probe itself accepts the upgrade form.

**A 101 is captured from headers only.** `capture` does not read the response
body for `101 Switching Protocols`: it records the status, the canonical
headers and the TLS fields, hashes the empty body, and closes the connection
immediately. No WebSocket frame is sent and no body is awaited, so a server
that keeps the connection open cannot hang the probe.

**A non-101 response is unchanged.** Every other status is read and hashed
exactly as before.

**The timeout and the rate limit are unchanged.** An upgrade probe is one
request through the same code path, so it counts as one request and is bounded
by the same per-request timeout as every other probe.

## Consequences

- varco can compare the upgrade handshake itself: the status and every response
  header of the 101 are captured and compared like a normal response.
- The probe never becomes a WebSocket client. It sends no frame and reads no
  frame, so a streaming or long-lived response after the upgrade is still not
  observed (see [limitations.md](../limitations.md), section 8).
- A hostile or buggy server cannot stall an upgrade probe by holding the
  connection open: the connection is closed as soon as the 101 headers arrive.
- Changes to request sending or TLS behavior require an adversarial review
  under [CONVENTIONS.md](../../CONVENTIONS.md); this ADR records the upgrade
  request path it covers.

## Sources

- GitHub issue #114, `task: probe HTTP upgrade requests and capture a 101
  response`.
- Silent-failure investigation of 2026-12-09, roadmap item 1.
