# AGENTS.md

Rules for anyone, human or agent, changing systemd. They are binding. If a
change has to break one, say so in the pull request and, where it is a design
decision, record it in an ADR.

systemd is a Go library for typed, validated systemd integration: unit
rendering and transient units, a manager contract with a Linux D-Bus
implementation, sd-notify and the watchdog, journald, socket activation,
descriptor custody, verified lifecycle handoff and redacted diagnostics. Its
requirements and design decisions are recorded in [docs/](docs/README.md).

## Docs first

No behaviour is added or changed before the documents that govern it say so.

- **PRDs** (`docs/prd/NNNN-title.md`, from [the template](docs/prd/TEMPLATE.md))
  state *what* the library does: problem, use cases, goals and non-goals,
  functional requirements `FR-SYSD-NN`, non-functional requirements
  `NFR-SYSD-NN`, API sketch, acceptance criteria mapped to named tests, open
  questions. This library's area code is `SYSD`.
- **ADRs** (`docs/adr/NNNN-title.md`, MADR style, from
  [the template](docs/adr/TEMPLATE.md)) state *how and why*: context, decision
  drivers, considered options with pros and cons, decision, consequences.
- **Lifecycle.** New PRDs and ADRs start as `Proposed` and are reviewed in a
  pull request; merged, they become `Accepted`. Implementation follows
  acceptance — for small changes in the same pull request, as separate
  commits, documents first.
- A decision made while implementing gets a new ADR **in the same pull
  request as the code**. Changing public API, adding a dependency, changing a
  wire format (the handoff document, journal or notify datagrams, D-Bus
  encodings), changing what diagnostics may contain, or changing error,
  ownership, concurrency or cancellation semantics always needs one.
- **Accepted ADRs are never edited**, except for their status line. To change
  a decision, add a new ADR with `Supersedes: ADR-NNNN` and set the old one to
  `Superseded by ADR-MMMM`.
- PRDs are kept current: a pull request that changes behaviour updates the
  requirements it touches. Requirement IDs are never reused or renumbered.
- [docs/README.md](docs/README.md) indexes every PRD and ADR with its status;
  update it whenever a document is added or changes status.
- **Traceability.** Tests cite the requirement they verify in a comment
  (`// FR-SYSD-03`). Every functional requirement has at least one test.

## Public API

- The public API is every exported identifier outside `internal/`. It is
  documented, covered by tests and changed only through an ADR.
- Implementation details live under `internal/` or stay unexported. Do not
  export something only to test it; test from inside the package instead.
- Test helpers used only by this repository are internal; the `Manager`
  conformance suite in `internal/conformance` is not public yet (PRD-0001
  Q1).
- Versioning follows semver. While the major version is `0`, a minor release
  may break the API; every break is listed in `CHANGELOG.md` and backed by an
  ADR.

## Layout

- `.` (package `systemd`): unit names, directives, sections, units and
  `Render`; transient service and scope properties; the `Manager` contract,
  job and unit-state types; and the shared sentinel errors, including
  `ErrUnsupportedPlatform`.
- `dbus/`: the `Manager` implementation over systemd's D-Bus API, the narrow
  `Bus` transport and its godbus adapter.
- `notify/`: sd-notify state messages and the watchdog.
- `journal/`: Journal Native Protocol entries and an `io.Writer`.
- `activation/`: socket-activation environment parsing and descriptor
  custody.
- `custody/`: close-on-exec descriptor sets.
- `handoff/`: systemd snapshots as `lifecycle` handoff artifacts and verified
  adoption.
- `diagnostics/`: bounded, redacted unit diagnostic packs.
- `internal/conformance/`: behavioural suite for `Manager` implementations.
- `docs/`: PRDs, ADRs and their index.

Host integrations live in `*_linux.go` files; the matching `*_other.go`
files return `ErrUnsupportedPlatform`. Portable contracts and rendering build
on every platform.

## Engineering rules

1. **Small, explicit contracts.** Every exported type and function documents
   its behaviour, errors, ownership, concurrency safety and cancellation.
2. **Dependencies.** Standard library, `github.com/justusperillieux/lifecycle`
   (and through it `github.com/justusperillieux/concurrency`),
   `github.com/godbus/dbus/v5` and `golang.org/x/sys` only. A new dependency
   needs an ADR.
3. **Errors.** Sentinel errors are part of the API; wrap with `%w` and test
   with `errors.Is`/`errors.As`.
4. **Context.** Operations that block or do I/O take `ctx context.Context`
   first and honour cancellation.
5. **Ownership.** Every type that holds descriptors or connections states who
   owns and closes them; failure paths close what they created and join the
   close errors.
6. **No logging in the library.** Report through return values; never write
   to stdout/stderr or a global logger. Diagnostics never carry environment
   values, command arguments, credentials or arbitrary journal fields.
7. **Concurrency.** Every exported type states whether it is safe for
   concurrent use; tests run with the race detector.

## Testing

- Unit tests for every package, using injected transports, environments,
  descriptor operations and clocks instead of a live systemd.
- Real-time waits in tests serve only as safety timeouts or bounded
  "nothing happens" checks; prefer `testing/synctest` for new tests that
  involve time or goroutine coordination.
- `*_linux_test.go` tests exercise real sockets and descriptors on Linux;
  `*_other_test.go` tests check the unsupported-platform stubs.
- Code must build on every supported target: check with
  `GOOS=windows go vet ./...` and `GOOS=linux GOARCH=386 go build ./...`
  (CI runs both).
- `repository_contract_test.go` pins the repository contract (Go floor,
  sibling module versions, CI gates).
- Tests are deterministic and pass with `go test -race -count=3 ./...`.

## Workflow

- Branch from `main`, open a pull request, merge only with green CI. Nothing
  is pushed to `main` directly.
- Commit subjects use conventional-commit prefixes (`feat:`, `fix:`,
  `refactor:`, `docs:`, `test:`, `ci:`, `chore:`; `!` for breaking changes)
  and say what changed; the body says why.
- Before opening a pull request:

  ```sh
  gofmt -l .                     # prints nothing
  go vet ./...
  go test -race -count=1 ./...
  golangci-lint run ./...
  go mod tidy && git diff --exit-code go.mod go.sum
  ```

  This repository is a single module. The optional `.pre-commit-config.yaml`
  runs gofmt, vet and the tests as local hooks.
- CI workflows pin every action to a full commit SHA, use only `push` and
  `pull_request` triggers (never `pull_request_target`) and read-only
  permissions. Dependabot keeps Go modules and actions current.
- Releases are tags `vX.Y.Z` on `main`, with the changelog section as
  release notes.
