# systemd

`systemd` is a Go library for typed, validated integration with systemd:
unit files and transient units, a manager contract with a Linux D-Bus
implementation, sd-notify and the watchdog, journald, socket activation,
descriptor custody, verified lifecycle handoff and redacted unit
diagnostics. It is for Go developers who write services and supervisors
that run under systemd or manage units on a Linux host, and who want
explicit ownership of descriptors and errors they can test.

## Installation

```bash
go get github.com/justusperillieux/systemd@v0.1.1
```

Requires Go 1.25 or newer. Import the root package as:

```go
import systemd "github.com/justusperillieux/systemd"
```

## Example

This executable renders a validated service unit to standard output:

```go
package main

import (
	"log"
	"os"

	systemd "github.com/justusperillieux/systemd"
)

func main() {
	name := must(systemd.NewUnitName("demo.service"))
	description := must(systemd.NewDirective("Description", "demo"))
	execStart := must(systemd.NewDirective("ExecStart", "/usr/bin/true"))
	unitSection := must(systemd.NewSection("Unit", description))
	serviceSection := must(systemd.NewSection("Service", execStart))
	unit := must(systemd.NewUnit(name, unitSection, serviceSection))

	if err := systemd.Render(os.Stdout, unit); err != nil {
		log.Fatal(err)
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return value
}
```

Running it prints:

```ini
[Unit]
Description=demo

[Service]
ExecStart=/usr/bin/true
```

## Scope

The module provides:

- validated unit names, directives, deterministic unit rendering, and transient-unit properties;
- a transport-neutral manager contract and a Linux D-Bus implementation;
- sd-notify and watchdog support;
- bounded journald datagrams;
- socket activation and independently owned descriptor custody;
- versioned lifecycle handoff with live unit and descriptor-identity checks; and
- bounded, redacted, data-only unit diagnostics.

## Packages

- `systemd`: typed units, transient properties, and the manager contract.
- `dbus`: systemd D-Bus manager implementation.
- `notify`: sd-notify state and watchdog messages.
- `journal`: bounded structured journal messages and an `io.Writer`.
- `activation`: validated systemd socket-activation descriptors.
- `custody`: close-on-exec descriptor ownership and duplication.
- `handoff`: canonical `lifecycle` handoff artifacts and verified adoption.
- `diagnostics`: safe allowlisted unit diagnostics and redacted journal lines.

Linux host integrations use platform syscalls. Portable contracts and unit rendering remain available on other platforms, where host-only constructors report unsupported behavior.

## Dependencies

- [`github.com/justusperillieux/lifecycle`](https://github.com/justusperillieux/lifecycle)
  `v0.2.1` for handoff artifacts (it brings in
  [`github.com/justusperillieux/concurrency`](https://github.com/justusperillieux/concurrency)
  `v0.4.0`).
- [`github.com/godbus/dbus/v5`](https://github.com/godbus/dbus) for the D-Bus
  transport.
- [`golang.org/x/sys`](https://pkg.go.dev/golang.org/x/sys) for Linux
  descriptor, pidfd and clock system calls.

Diagnostics is deliberately implemented as a neutral local DTO and reader boundary. Higher layers may translate its packs into another diagnostics abstraction without making this module depend on it.

## Design constraints

- Keep public contracts independent of product-specific resource types.
- Keep the dependency graph acyclic; imports point toward lower-level mechanisms.
- Leave generic lifecycle transfer to `lifecycle/handoff`; this module adds only systemd unit and descriptor metadata.
- Keep descriptor ownership out of serializable handoff snapshots; successful adoption owns independent duplicates.
- Exclude environment values, command arguments, credentials, and arbitrary journal fields from diagnostic packs.

## Documentation

- API reference: [pkg.go.dev/github.com/justusperillieux/systemd](https://pkg.go.dev/github.com/justusperillieux/systemd)
- Requirements and design decisions: [docs/README.md](docs/README.md)
  (PRD and ADRs)

## Contributing

Contributions are welcome through pull requests; nothing is pushed to `main`
directly. Read [AGENTS.md](AGENTS.md) first: it describes the docs-first
process, the public API rules and the checks to run before opening a pull
request.

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) and
[NOTICE](NOTICE).
