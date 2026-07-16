# go-systemd

Typed systemd units, transient services, journald, notify, sockets, and FD custody for Go.

> **Status:** Initial repository scaffold; the public API has not been implemented yet.

Module path: `github.com/justusschock/go-systemd`

## Scope

Grid-independent systemd integration for unit rendering and control, transient units, sd-notify, journald, socket activation, and descriptor custody.

This library is private, Grid-independent, and intended for reuse by future Go projects.

## Target platform dependencies

Required imports:

- [`go-lifecycle`](https://github.com/justusschock/go-lifecycle)

Optional adapter imports:

- [`go-diagnostics`](https://github.com/justusschock/go-diagnostics)

Optional integrations must remain one-way: concrete adapters import their neutral contracts, never the reverse.

## Design constraints

- Keep public contracts independent of Grid and product-specific resource types.
- Keep the dependency graph acyclic; imports point toward lower-level mechanisms.
- Put generic lifecycle transfer in `go-lifecycle/handoff` and finite resource-right transfer in `go-resources/handoff`.
- Use `go-cache` only for reconstructible, disposable state, never correctness-critical state.

## Development

Install and run the repository hooks:

```bash
pre-commit install
pre-commit run --all-files
```

Once the module implementation exists, run its Go checks with:

```bash
go test ./...
```

Local implementation plans live under `docs/` and are intentionally excluded from Git.

## License

Apache License 2.0. See [LICENSE](LICENSE).
