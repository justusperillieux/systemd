# ADR 0002: Wrap validation causes with %w

| Field | Value |
|---|---|
| Status | Accepted |
| Date | 2026-12-11 |
| Deciders | Justus Perillieux |
| Supersedes | — |
| Related | PRD-0001 |

## Context

Root-package validation (`UnitState`, `Job`, `JobResult` and the transient
unit properties) returned errors such as
`fmt.Errorf("%w: name: %v", ErrInvalidProperties, err)`: the package
sentinel was wrapped, the inner cause was only formatted. `errors.Is` matched
`ErrInvalidProperties` but not the cause, for example `ErrInvalidUnitName`.
The sub-packages already wrapped both with `%w`, and the `errorlint` linter
flags the non-wrapping verb.

## Decision drivers

- D1 Callers can test for the specific cause, not only the category.
- D2 One error convention across the module.
- D3 The public CI lint gate passes without exclusions.

## Considered options

1. **Wrap both with `%w`**
   - Pro: D1, D2, D3; Go supports several `%w` verbs since 1.20.
   - Con: `errors.Is` now also matches inner sentinels; code that relied on
     them *not* matching would change behaviour.
2. **Keep `%v` and exclude the lint rule**
   - Pro: no behaviour change.
   - Con: two conventions in one module; the cause stays unreachable.

## Decision

We will wrap both the package sentinel and the inner cause with `%w` in
every root-package validation error.

## Consequences

### Positive
- `errors.Is(err, ErrInvalidUnitName)` and similar checks work through the
  category sentinel, as in the sub-packages.

### Negative
- A behaviour change for callers that compared causes; none existed before
  the first public release, and no test depended on it.

### Follow-ups
- `TestTransientUnitValidationWrapsCause` covers the wrapped cause.
