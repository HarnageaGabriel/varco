# ADR 0013: Report a one-sided probe failure as a difference

## Status

Accepted (2026-12-09)

## Context

`runCase` stopped on the first probe error and returned an `INCONCLUSIVE` case
([`internal/engine/run.go`](../../internal/engine/run.go), `runCase`). The old
endpoint is probed first, so an old-side timeout meant the new endpoint was
never probed, and a new-side timeout discarded the old endpoint's answer. A
one-sided timeout or TLS handshake failure therefore looked the same as an
unobservable case, even though one endpoint had answered and the other had
not. That is the silent failure the migration walk-through calls out in
behaviors 2 and 6.

## Decision

**Both sides are always attempted.** A failed probe on one endpoint never stops
the other endpoint from being probed for that case. This is what makes a
one-sided failure observable at all.

**Exactly one failure, of the right kind, is a difference.** When one endpoint
answers and the other fails with a context deadline or a TLS handshake error,
the case is `DIFFERENT` with a new stable code `VAR-CMP-0008` and a difference
field of `probe.timeout` or `probe.handshake`. The failing side's value is
`timeout` or `TLS handshake failure`; the answering side's value is its status.
The difference goes through `policy.Evaluate`, so an exceptions file accepts it
with `match.field: probe.timeout` or `probe.handshake` like any other field.
With `--repeat` greater than 1, this applies only when the failing side produced
no successful observation at all in the case and the other side answered every
repeat; a side that answered an earlier repeat and then failed is instability of
that endpoint, so the case stays `INCONCLUSIVE` with `VAR-NET-0001`. The
answering side's repeats are checked for instability like the normal path: an
unstable status makes the case `INCONCLUSIVE` with `unstable status`, and other
unstable fields are reported without changing the one-sided verdict.

**Every other probe error stays inconclusive.** Two failed sides, a
non-timeout/non-handshake I/O error, or a diagnostic error keeps the case
`INCONCLUSIVE` with `VAR-NET-0001`, because those errors do not show which
endpoint behaves differently, or may be a transient network fault.

**What counts as a handshake error.** A handshake failure is detected by the
`crypto/tls` error types the prober wraps (`tls.RecordHeaderError`,
`tls.AlertError`, `*tls.CertificateVerificationError`), never by comparing
error strings (CONVENTIONS.md, Diagnostics). The TLS versions check has one
narrow exception: a received alert surfaces from `crypto/tls` over a socket as
an unexported type, so the four refusal alerts are recognised by their text, and
the tests run against a real `crypto/tls` server to catch a changed text. A peer that aborts the connection
during the handshake surfaces as a plain socket error, indistinguishable from a
response-read error, so it stays `INCONCLUSIVE`.

**Cancellation and `--dry-run` are unchanged.** A cancelled run context still
makes the case a skipped case, and `--dry-run` still lists the requests without
probing.

## Consequences

- A one-sided timeout or handshake failure now fails the run with exit code 1
  (`DIFFERENT`) instead of 3 (`INCONCLUSIVE`), and the failing side is visible
  in the report. The answering side is still reported, so the failure is not
  hidden.
- A genuinely transient timeout on one endpoint is now a difference. An
  operator who accepts it does so explicitly with an exceptions entry; a run
  that wants to tolerate it is reviewable.
- A two-sided failure, or a failure that is not a timeout or handshake, keeps
  the earlier `INCONCLUSIVE`/`VAR-NET-0001` behavior, so a broken network is
  not mistaken for a behavioral difference.
- The new diagnostic has a generated page under
  [docs/diagnostics/VAR-CMP-0008.md](../diagnostics/VAR-CMP-0008.md), and the
  report's `cases[].differences[]` shape and schema are unchanged: only a new
  `code` value and field names appear.

## Sources

- GitHub issue #111, `task: report a one-sided probe failure as a difference`.
- Silent-failure investigation of 2026-12-09, roadmap item 1.
- [ADR 0007](0007-verdict-model.md): per-case outcome, aggregate verdict and
  exit code.
- [`internal/probe/probe.go`](../../internal/probe/probe.go): the probe returns
  the timeout and handshake error the engine classifies.
