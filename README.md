# go-systemd

Typed, Grid-independent systemd integration for Go.

> **Status:** Initial pre-1.0 implementation. Public contracts may still evolve.

Module path: `github.com/justusperillieux/systemd`

## Installation

Add the module to a Go 1.22 or newer project:

```bash
go get github.com/justusperillieux/systemd@v0.2.0
```

The repository is private, so the Go tool must be authenticated for
`github.com/justusschock`.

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

This library is private, Grid-independent, and intended for reuse by future Go projects.

## Packages

- `systemd`: typed units, transient properties, and the manager contract.
- `dbus`: systemd D-Bus manager implementation.
- `notify`: sd-notify state and watchdog messages.
- `journal`: bounded structured journal messages and an `io.Writer`.
- `activation`: validated systemd socket-activation descriptors.
- `custody`: close-on-exec descriptor ownership and duplication.
- `handoff`: canonical `go-lifecycle` artifacts and verified adoption.
- `diagnostics`: safe allowlisted unit diagnostics and redacted journal lines.

Linux host integrations use platform syscalls. Portable contracts and unit rendering remain available on other platforms, where host-only constructors report unsupported behavior.

## Dependencies

Lifecycle transfer imports:

- [`go-lifecycle`](https://github.com/justusperillieux/lifecycle) `v0.2.0`

Diagnostics is deliberately implemented as a neutral local DTO and reader boundary. Higher layers may translate its packs into another diagnostics abstraction without making this module depend on it.

## Design constraints

- Keep public contracts independent of Grid and product-specific resource types.
- Keep the dependency graph acyclic; imports point toward lower-level mechanisms.
- Put generic lifecycle transfer in `go-lifecycle/handoff` and finite resource-right transfer in `go-resources/handoff`.
- Keep descriptor ownership out of serializable handoff snapshots; successful adoption owns independent duplicates.
- Exclude environment values, command arguments, credentials, and arbitrary journal fields from diagnostic packs.

## Development

Install and run the repository hooks:

```bash
pre-commit install
pre-commit run --all-files
```

Run the Go checks with:

```bash
go test -race ./...
go vet ./...
```

Local implementation plans live under `docs/` and are intentionally excluded from Git.

## License

Apache License 2.0. See [LICENSE](LICENSE).
