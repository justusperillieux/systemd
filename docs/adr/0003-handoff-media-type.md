# ADR 0003: Handoff media type in the justusperillieux namespace

| Field | Value |
|---|---|
| Status | Accepted |
| Date | 2026-12-11 |
| Deciders | Justus Perillieux |
| Supersedes | — |
| Related | PRD-0001 |

## Context

The handoff media type was `application/vnd.justusschock.systemd-handoff+json`, named after the account the module lived under before it moved to
`github.com/justusperillieux/systemd`. The executor and
reconciliation modules use `application/vnd.justusperillieux.*` media types
for their artifacts.

## Decision drivers

- D1 Media types name the module's current owner, consistently across the
  libraries.
- D2 Avoid breaking artifacts that already exist in the wild.

## Considered options

1. **Rename before the first public release**
   - Pro: D1; no public release ever exported the old type.
   - Con: artifacts exported by pre-release builds can no longer be adopted.
2. **Keep the old name**
   - Pro: D2.
   - Con: a permanent name from a former namespace.

## Decision

We will use `application/vnd.justusperillieux.systemd-handoff+json` from v0.1.0 on.

## Consequences

### Positive
- Consistent naming with the other justusperillieux libraries.

### Negative
- Artifacts written by earlier private builds are rejected by `handoff.Adopt`.

### Follow-ups
- None.
