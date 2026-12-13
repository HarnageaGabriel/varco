# ADR 0007: Separate outcomes, verdicts, and exit codes

## Status

Accepted

## Context

A comparison needs to distinguish what happened to one case, what the complete
run proves, and how a caller should react. Collapsing those concerns loses
coverage information and can let a large number of passing routes hide one
regression.

Comparison and acceptance policy are separate concerns too. Operators need to
see every observed difference even when an explicit rule permits it.

## Decision

Varco keeps three layers separate: per-case outcome, aggregate verdict, and
process exit code.

Each case has one outcome:

- `EQUIVALENT`: every compared field matches after applying policy.
- `DIFFERENT`: at least one observed difference is not accepted by policy.
- `INCONCLUSIVE`: one or both endpoints could not be observed because of a
  dial, TLS, timeout, or read error, or because the request budget skipped the
  case.

The aggregate verdict is `DIFFERENT` when any case is `DIFFERENT`; otherwise it
is `INCONCLUSIVE` when any case is `INCONCLUSIVE`; otherwise it is
`EQUIVALENT`. There is no percentage threshold: one regression on one route
outweighs any number of passing cases.

Coverage is reported beside the verdict: planned, executed, and skipped case
counts, plus the plan's unsupported-findings count. `EQUIVALENT` therefore
means equivalent on the covered cases, and every report states what was not
covered.

The comparator reports every observed difference. A separate policy evaluator
uses profiles and an exceptions file to decide which differences count.
Accepted differences remain visible in reports, marked accepted and carrying
the reason.

Exit codes are 0 for `EQUIVALENT`, 1 for `DIFFERENT`, 3 for `INCONCLUSIVE`, 2
for usage errors, and 4 for internal errors. The existing "probe failed"
meaning of 3 is a subset of `INCONCLUSIVE`. When a run has both different and
inconclusive cases, `DIFFERENT` and exit code 1 win: a proven regression is more
actionable than missing data, while the report still lists every inconclusive
case.

## Consequences

- A verdict cannot conceal either a proven regression or missing coverage.
- Policy can evolve without weakening the comparator's observations.
- Reports must retain accepted differences and incomplete cases.
- `varco diff` adopts this precedence in M3; today exit code 3 still takes
  precedence over exit code 1.

## Update 2026-10-20

The precedence this ADR decides is implemented for `varco diff` and for
`varco run`: exit code 1 (`DIFFERENT`) wins over exit code 3
(`INCONCLUSIVE`) when a comparison has both a proven difference and a case
that could not be observed.

- `varco diff` returns 1 as soon as one path differs and returns 3 only when
  no path differs and at least one probe failed (`internal/cli/cli.go`,
  `runDiff`).
- `varco run` returns the exit code of the aggregate verdict: 1 for
  `DIFFERENT`, 3 for `INCONCLUSIVE` (`internal/cli/run.go`, `runRun`).

The text above is left as it was written: the last bullet of Consequences
described the state of the code when the ADR was accepted, not a decision
that differs from it.

## Update 2026-12-13

A run that observed nothing is never `EQUIVALENT`. When zero cases were
executed — an empty plan, or every case skipped or excluded — the aggregate
verdict is `INCONCLUSIVE` and the exit code is 3 (`internal/model/model.go`,
`Verdict`). A verdict of `EQUIVALENT` on zero cases let a pipeline pass having
tested nothing (issue #132).

- `varco plan` keeps exit code 0 for an empty plan but warns on stderr that it
  produced no cases, so a wrong directory or `--ingress-class` is visible
  before a run (`internal/cli/plan.go`, `runPlan`).
- `varco diff` already exits 3 when no path could be compared (every probe
  failed); a proven difference on any path still exits 1
  (`internal/cli/cli.go`, `runDiff`).
