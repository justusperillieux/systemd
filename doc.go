// Package systemd provides typed, validated systemd values and the
// transport-neutral Manager contract.
//
// UnitName, Directive, Section and Unit are validated on construction and
// Render writes a Unit as a deterministic unit file. NewTransientService and
// NewTransientScope build validated, independently owned TransientUnit
// definitions. Manager controls persistent and transient units and waits for
// jobs; package dbus implements it over systemd's D-Bus API on Linux.
//
// Host integrations live in the sub-packages notify, journal, activation,
// custody, handoff and diagnostics. On platforms without systemd, their
// host constructors return ErrUnsupportedPlatform, while the portable
// contracts and rendering remain available. Errors wrap the sentinel errors
// of this package; test for them with errors.Is.
package systemd
