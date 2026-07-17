# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Validated systemd unit values, deterministic rendering, manager contracts, and transient-unit builders.
- Linux D-Bus manager implementation with portable unsupported-platform adapters.
- sd-notify, watchdog, journald, socket-activation, and descriptor-custody packages.
- Canonical `go-lifecycle` handoff artifacts with live unit-state and descriptor-identity verification.
- Bounded, redacted unit diagnostic packs with allowlisted properties and timestamp/message-only journal records.
