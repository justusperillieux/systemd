# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
While the major version is `0`, a minor release may break the API.

## [Unreleased]

## [0.1.1] - 2026-12-11

### Changed

- Requires `github.com/justusperillieux/concurrency` v0.4.0 and
  `github.com/justusperillieux/lifecycle` v0.2.1.

## [0.1.0] - 2026-12-11

First public release.

### Added

- Validated unit values: `NewUnitName` (normal, template and instance
  names), `NewDirective`, `NewSection`, `NewUnit`, escaping helpers, and
  deterministic unit-file rendering with `Render`.
- Transient units: `NewTransientService` and `NewTransientScope` with
  validated, independently owned service, scope and shared unit properties,
  including resource limits, dependencies, restart policy, timeouts and
  passed file descriptors.
- The `Manager` contract (reload, enable, disable, start, stop, restart,
  state, transient start and job waiting) with job, job-result and
  unit-state types and sentinel errors such as `ErrUnitNotFound`,
  `ErrUnitExists`, `ErrManagerClosed` and `ErrUnsupportedPlatform`.
- Package `dbus`: a `Manager` over systemd's D-Bus API for Linux, built on a
  narrow injectable `Bus` transport with a godbus adapter.
- Package `notify`: sd-notify state messages (`Ready`, `Reloading`,
  `Stopping`, `Status`, `MainPID`) and `RunWatchdog`.
- Package `journal`: bounded single-datagram Journal Native Protocol entries
  and an `io.Writer`.
- Package `activation`: socket-activation parsing with optional pidfd
  identity checks and close-on-exec descriptor custody.
- Package `custody`: owned, close-on-exec descriptor sets with adoption and
  duplication.
- Package `handoff`: systemd unit and descriptor snapshots as canonical
  `lifecycle` handoff artifacts, adopted only after live unit-state and
  descriptor-identity checks, using media type
  `application/vnd.justusperillieux.systemd-handoff+json` (ADR-0003).
- Root-package validation errors wrap both their sentinel and the inner
  cause, so `errors.Is` matches either (ADR-0002).
- Package `diagnostics`: bounded, redacted unit diagnostic packs with
  allowlisted properties and timestamp/message-only journal lines.
- Requirements and architecture decision records under `docs/`.

Requires Go 1.25 or newer and `github.com/justusperillieux/lifecycle` v0.2.0.

[Unreleased]: https://github.com/justusperillieux/systemd/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/justusperillieux/systemd/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/justusperillieux/systemd/releases/tag/v0.1.0
