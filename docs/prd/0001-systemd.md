# PRD 0001: systemd

| Field | Value |
|---|---|
| Status | Accepted |
| Implementation | Complete |
| Owners | Justus Perillieux |
| Related ADRs | ADR-0001 |
| Last updated | 2026-12-11 |

Recorded retrospectively for the first public release; describes the
library as implemented.

## 1. Problem and context

Go services that run under systemd, and supervisors that manage units on a
Linux host, talk to systemd through several small protocols: unit files,
the D-Bus manager API, sd-notify and the watchdog, the journald native
socket, socket activation through `LISTEN_*` variables, and inherited file
descriptors. Each is easy to get subtly wrong: unescaped or multi-line
values in unit files, template names passed where a concrete unit is
needed, descriptors leaked or closed twice across a handoff, environment
variables inherited by child processes, oversized journal datagrams, or
diagnostics that leak credentials from command lines and logs.

systemd provides typed, validated values for these protocols, a
transport-neutral `Manager` contract with a D-Bus implementation, and host
integrations with explicit descriptor ownership, bounded sizes and
redaction. Every host integration has an injectable seam so it can be
tested without a running systemd.

## 2. Users and use cases

- As a **service author**, I want to report readiness, reloads, status and
  watchdog pings to systemd, so that the unit's state reflects my service.
- As a **service author**, I want to receive socket-activated listeners with
  their names and own independent copies of them, so that I can serve on
  sockets systemd opened.
- As a **service author**, I want to write structured journal entries with
  arbitrary binary values, so that logs keep their fields.
- As a **supervisor author**, I want to start, stop, restart, enable and
  inspect units, run transient services and scopes, and wait for their jobs,
  through an interface I can fake in tests.
- As a **tool author**, I want to render validated unit files
  deterministically, so that generated units are safe and diffable.
- As an **upgrade orchestrator**, I want to hand a unit's state and open
  descriptors to a new process and have it adopt them only if the live unit
  and descriptors still match.
- As an **operator**, I want a bounded diagnostic pack for a failing unit
  that never contains environment values, command arguments or credentials.

## 3. Goals and non-goals

### Goals
- G1 Typed values that reject anything systemd would misparse, before any
  side effect.
- G2 A transport-neutral manager contract with a Linux D-Bus implementation
  and narrow, injectable transports.
- G3 Explicit, documented ownership of every descriptor and connection,
  including on failure paths.
- G4 Bounded memory and datagram sizes; redacted, data-only diagnostics.
- G5 Portable contracts that build on every platform, with host
  integrations reporting `ErrUnsupportedPlatform` where systemd is absent.

### Non-goals
- NG1 Parsing or editing existing unit files; only rendering.
- NG2 Auxiliary units in `StartTransientUnit`, and transient unit kinds
  other than services and scopes.
- NG3 journald's sealed-memfd fallback for entries larger than 64 KiB.
- NG4 Logind, networkd, resolved or other systemd components.
- NG5 Transferring rights other than unit and descriptor metadata through
  handoff; generic lifecycle transfer belongs to `lifecycle/handoff`.

## 4. Functional requirements

| ID | Requirement | Priority (MUST/SHOULD/MAY) |
|---|---|---|
| FR-SYSD-01 | `NewUnitName` and `UnitName.Validate` accept normal, template (`name@.service`) and instance (`name@x.service`) names that are non-empty, at most 255 bytes, valid UTF-8 without NUL, CR or LF, have a non-empty stem and one of the suffixes `.service`, `.socket`, `.device`, `.mount`, `.automount`, `.swap`, `.target`, `.path`, `.timer`, `.slice`, `.scope`, do not start with `@`, and use only ASCII letters, digits and `:_.-\` besides `@`. `ValidateConcrete` additionally rejects templates and instances of units other than service, socket, target, timer and path. Failures match `ErrInvalidUnitName`. | MUST |
| FR-SYSD-02 | `NewDirective` accepts a key that starts with an ASCII letter followed by letters, digits or hyphens, and a value (empty allowed) of at most 1 MiB that is valid UTF-8 without NUL, CR or LF and does not end in an odd number of backslashes (`ErrInvalidDirective`). `NewSection` applies the same identifier rule to the name (`ErrInvalidSection`), validates and copies its directives in order. `NewUnit` requires at least one section and unique section names (`ErrInvalidUnit`) and copies its sections. | MUST |
| FR-SYSD-03 | `EscapeUnitNameComponent` maps `/` to `-`, keeps ASCII letters, digits, `:`, `_` and non-leading `.`, escapes every other byte as lowercase `\xHH`, and rejects empty, invalid UTF-8 or NUL/newline input. `EscapeSpecifierPercents` doubles every `%`, preserves all other bytes, and rejects values that are invalid directive values or would exceed 1 MiB after escaping. | MUST |
| FR-SYSD-04 | `Render` validates the unit before writing anything, then writes `[Unit]` first, `[Install]` last and other sections in lexical order, preserves directive order, separates sections with a blank line, writes the whole file in one call, returns writer errors and reports short writes as `io.ErrShortWrite`. | MUST |
| FR-SYSD-05 | `UnitProperties.Validate` accepts a single-line description, an optional plain slice name (`-.slice` or a hierarchy without empty components), an optional positive `CPUQuotaPerSecond` in whole microseconds, an optional `MemoryMaxBytes`, and `After`, `Wants` and `Requires` lists of unique concrete unit names. `ServiceProperties.Validate` additionally requires exactly one `ExecStart` with an absolute path and a non-empty argument vector, environment keys matching `[A-Za-z_][A-Za-z0-9_]*` with UTF-8 values without NUL, an absolute working directory if set, user and group names or numeric IDs systemd accepts, a valid `RestartPolicy` (empty means `no`), non-negative whole-microsecond timeouts, and at most 768 file descriptors with numbers in the D-Bus handle range and non-empty, printable-ASCII names without `:`. Failures match `ErrInvalidProperties`. | MUST |
| FR-SYSD-06 | `ScopeProperties.Validate` requires at least one PID, each positive, within `pid_t` and unique. `TransientUnit.Validate` requires a concrete name and exactly one of `Service` (with a `.service` name) or `Scope` (with a `.scope` name). `NewTransientService` and `NewTransientScope` validate an independently owned copy; every `Clone` copies slices, maps and pointers. | MUST |
| FR-SYSD-07 | `JobMode.Validate` accepts `replace`, `fail`, `isolate`, `ignore-dependencies` and `ignore-requirements` (`ErrInvalidJobMode`). `UnitState.Validate` requires a concrete name and non-empty, single-line UTF-8 load, active and sub states of at most 255 bytes (`ErrInvalidState`). `Job.Validate` requires a non-zero ID and a concrete unit (`ErrInvalidJob`); `JobResult.Validate` also requires a valid outcome (`ErrInvalidJobResult`). The manager sentinel errors are stable. | MUST |
| FR-SYSD-08 | Every `Manager` checks an already-canceled context before validation, closed state or side effects; accepts only concrete unit names; retains each job's terminal result until `Close` so concurrent and late waiters get the same value; does not consume a result or cancel the systemd job when a waiter is canceled; returns `ErrUnitExists` from `StartTransient` for any loaded name; and on `Close` is idempotent, releases subscriptions, discards results, unblocks waiters with `ErrManagerClosed` and makes every later operation return `ErrManagerClosed`. | MUST |
| FR-SYSD-09 | `dbus.NewWithBus` rejects a nil or typed-nil bus (`ErrInvalidBus`), subscribes to the manager's `JobRemoved` signal and calls `Subscribe`, and owns the bus whether construction succeeds or fails, closing it (and any subscription) on failure. `dbus.New` rejects a nil connector (`ErrInvalidConnector`) and calls it once. `ConnectSystemBus` opens the system bus with godbus on Linux; on other platforms `New` and `ConnectSystemBus` return `ErrUnsupportedPlatform`. | MUST |
| FR-SYSD-10 | The D-Bus manager maps `Reload`, `Enable` (`EnableUnitFiles([name], false, false)`), `Disable` (`DisableUnitFiles([name], false)`), `Start`, `Stop` and `Restart` (`StartUnit`/`StopUnit`/`RestartUnit(name, mode)`, job parsed from `/org/freedesktop/systemd1/job/N`) and `State` (`GetUnit` then `GetAll` of the unit interface, reading `Id`, `LoadState`, `ActiveState`, `SubState`). Replies of the wrong shape or invalid content return `ErrMalformedReply`. D-Bus errors `NoSuchUnit`, `LoadFailed` and `UnknownObject` match `ErrUnitNotFound`; `UnitExists` and `UnitAlreadyExists` match `ErrUnitExists`; the D-Bus error stays reachable. | MUST |
| FR-SYSD-11 | `StartTransient` calls `StartTransientUnit(name, "fail", properties, [])` with systemd's property names and D-Bus signatures (for example `ExecStart` as `a(sasb)`, `ExtraFileDescriptors` as `a(hs)`, scope `PIDs` as `au`, timeouts and CPU quota in microseconds), omits unset optional properties, passes close-on-exec duplicates of the caller's descriptors and closes them when the call returns, leaving the caller's descriptors open. | MUST |
| FR-SYSD-12 | `Wait` accepts only jobs created by the same manager (`ErrInvalidJob`). A `JobRemoved` signal completes a job only when its ID, job path and unit all match; malformed signals are ignored. If the signal stream closes, the manager becomes terminal and waiters receive `ErrManagerClosed`. | MUST |
| FR-SYSD-13 | The godbus transport calls the systemd destination with wire values, converts replies and signal bodies into plain Go values with object paths and variants unwrapped, delivers subscribed signals until the subscription is closed, and preserves remote D-Bus error names together with their cause. | MUST |
| FR-SYSD-14 | `notify.New` and `NewWithMonotonicClock` reject nil dependencies (`ErrInvalidClient`), read and always unset `NOTIFY_SOCKET`, return a disabled client whose methods are no-ops when it is absent, accept an absolute path or an `@` abstract address (sent with a leading NUL) and reject anything else with `ErrInvalidSocket`, and close the dialed socket if unsetting the variable fails. `NewSystem` uses the process environment and a Unix datagram socket on Linux and returns `ErrUnsupportedPlatform` elsewhere. | MUST |
| FR-SYSD-15 | An enabled client sends exactly `READY=1`, `STOPPING=1`, `WATCHDOG=1`, `STATUS=<text>`, `MAINPID=<pid>` and `RELOADING=1\nMONOTONIC_USEC=<µs>`, one datagram each. Multi-line or invalid UTF-8 status and PIDs outside 1 to 2³¹−1 return `ErrInvalidState` without writing; a monotonic clock failure sends nothing; short writes return `io.ErrShortWrite`. `Close` is idempotent and interrupts a blocked write; later sends return `io.ErrClosedPipe`. | MUST |
| FR-SYSD-16 | `RunWatchdog` reads and always unsets `WATCHDOG_USEC` and `WATCHDOG_PID`; returns nil when the watchdog is not configured or `WATCHDOG_PID` names another process; returns `ErrInvalidWatchdog` for malformed values; otherwise pings at half the interval until the context ends (returning its error) or a send fails. An already-canceled context returns immediately, and cancellation closes the client to interrupt a blocked write. | MUST |
| FR-SYSD-17 | `journal.Writer.Send` encodes one entry per datagram with fields in order and repeated names preserved, as `NAME=value\n` when the value has no newline (NUL bytes allowed) and as `NAME\n<64-bit little-endian length>value\n` otherwise. Field names must be 1 to 64 bytes of `A-Z`, `0-9` and `_`, not starting with `_` or a digit (`ErrInvalidField`); an entry needs at least one field (`ErrInvalidEntry`); values over `MaxFieldValueBytes` or entries over 64 KiB return `ErrEntryTooLarge`. Nothing is written when validation fails. `Write` sends its argument as a `MESSAGE` field. | MUST |
| FR-SYSD-18 | `NewWriter` rejects a nil or typed-nil writer (`ErrInvalidWriter`) and owns it if it is an `io.Closer`. Short writes return `io.ErrShortWrite`; concurrent entries never interleave; `Close` is idempotent, interrupts a blocked send, gives every caller the same result, and later sends return `io.ErrClosedPipe`. `journal.New` connects to `/run/systemd/journal/socket` with a best-effort 8 MiB send buffer on Linux and returns `ErrUnsupportedPlatform` elsewhere. | MUST |
| FR-SYSD-19 | `custody.Validate` requires non-negative, unique descriptor numbers and names of at most 255 printable ASCII bytes without `:` (empty names allowed). `Adopt` takes ownership only after validation succeeds. `Duplicate` creates close-on-exec copies the set owns while the caller keeps the sources, rejects a duplicator result that is negative, equals a source or repeats (`ErrInvalidDescriptor`) and closes partial copies, joining close errors. `Set.Descriptors` returns a metadata copy with borrowed numbers; `Set.Duplicate` creates an independent set (`ErrClosed` after close); `Close` attempts every descriptor once, joins errors and is safe concurrently. Nil operations return `ErrInvalidOperations`. `SystemOperations` works on Linux and returns `ErrUnsupportedPlatform` elsewhere. | MUST |
| FR-SYSD-20 | `activation.FromEnvironment` and `FromEnvironmentWithIdentity` reject an invalid process ID (`ErrInvalidProcessID`), nil operations (`ErrInvalidOperations`) or a nil environment (`ErrInvalidEnvironment`), and always unset `LISTEN_PID`, `LISTEN_FDS`, `LISTEN_FDNAMES` and `LISTEN_PIDFDID`. They return no listeners when `LISTEN_PID` is absent or names another process, when a present `LISTEN_PIDFDID` differs from a resolved identity, or when `LISTEN_FDS` is absent; malformed values or a name count that differs from `LISTEN_FDS` return `ErrInvalidEnvironment`. Descriptors start at 3 and are named from `LISTEN_FDNAMES` (empty names allowed) or `unknown`. Matching descriptors are duplicated close-on-exec; the caller keeps the sources; duplicates are closed if duplication or scrubbing fails. `Listeners` offers `Descriptors`, `Len`, `Duplicate` and `Close`. | MUST |
| FR-SYSD-21 | `activation.FromSystem` reads the process environment and the current process's pidfd identity on Linux, marks the inherited descriptors close-on-exec, duplicates them and then closes the inherited sources, and never closes sources before the environment has been validated. On other platforms it returns `ErrUnsupportedPlatform`. | MUST |
| FR-SYSD-22 | `handoff.Snapshot.Validate` checks the unit state, a sender PID in 1 to 2³¹−1, and descriptor metadata (numbers within 32 bits, custody rules) and returns `ErrInvalidSnapshot`. `Exporter.Export` checks the context first, validates the snapshot (`lifecycle.ErrInvalidArtifact`), and encodes it as canonical JSON with descriptors sorted by name and number, in a `lifecycle` handoff artifact with media type `MediaType` and version 1. It neither retains nor mutates the snapshot, and the artifact carries no live descriptor. | MUST |
| FR-SYSD-23 | `NewAdopter` rejects nil collaborators (`ErrInvalidAdopter`). `Adopter.Adopt` validates the artifact, media type, version (`ErrUnsupportedVersion`) and a strict JSON document (no unknown fields, descriptors present, no trailing data; `lifecycle.ErrInvalidArtifact`) before any side effect; requires the live unit state to equal the exported one (`ErrUnitStateMismatch`); duplicates the descriptors close-on-exec and requires each duplicate's device and inode to match (`ErrDescriptorMismatch`); and checks the context between steps. Any failure after duplication closes the duplicates. `Adoption.Snapshot` returns a copy, `Descriptors` borrowed metadata, and `Close` closes once and gives every concurrent caller the same result. | MUST |
| FR-SYSD-24 | `diagnostics.NewAdapter` rejects nil readers (`ErrInvalidAdapter`). `Collect` requires a concrete unit name, reads the manager snapshot, and validates it before reading the journal: the state must name the requested unit, labels must use `[A-Za-z0-9._-]`, timestamps must be JSON-encodable, properties must be unique and in the allowlist `Description`, `Type`, `Restart`, `Slice`, `User`, `Group` (`ErrUnsafeProperty`, without echoing the value), and descriptor names must satisfy custody rules (`ErrInvalidSnapshot`). Properties and descriptor names are sorted and timestamps normalised to UTC. A reader failure returns the partial pack with `ManagerReachable` set accordingly and no error text in the pack; cancellation is checked between readers. | MUST |
| FR-SYSD-25 | Text admitted to a pack is redacted: values of credential-like names (password, passwd, token, access and refresh tokens, secret, client secret, credential, API key, private key, session ID, cookie, authorization) in quoted, unquoted and command-style assignments, `Authorization`, `Proxy-Authorization` and `Cookie` header values, bearer tokens, digest authorization parameters and multi-part cookie assignments become `[REDACTED]`, and `Pack.Redacted` is set. | MUST |
| FR-SYSD-26 | A pack holds at most 100 newest-first journal lines (the reader is asked for 101 to detect truncation), each message at most 4 KiB, property values at most 1 KiB, the result at most 255 bytes, at most 128 descriptor names, and at most 64 KiB of variable text in total, shared fairly among the remaining journal lines. Invalid UTF-8 is replaced. Any cut sets `Pack.Truncated`. | MUST |

## 5. Non-functional requirements

| ID | Requirement | Measure |
|---|---|---|
| NFR-SYSD-01 | Concurrency safety: `Manager` implementations, `notify.Client`, `journal.Writer`, `custody.Set`, `handoff.Adoption` and `diagnostics.Adapter` (with safe readers) are safe for concurrent use as documented. | `TestManagerConformance`, `TestWriterSerializesConcurrentEntriesAsWholeDatagrams`, `TestSetCloseIsSafeUnderConcurrency`, `TestAdoptionCloseIsConcurrentIdempotentAndSharesResult`, `TestAdapterIsSafeForConcurrentCollection`; `go test -race -count=1 ./...` in CI. |
| NFR-SYSD-02 | Portability: portable contracts and rendering build on every platform; host constructors return `ErrUnsupportedPlatform` off Linux; production code builds for 32-bit Linux. | CI `cross` job (`GOOS=windows GOARCH=amd64 go vet ./...`, `GOOS=linux GOARCH=386 go build ./...`); `*_other_test.go` tests. |
| NFR-SYSD-03 | Dependencies: standard library, `github.com/justusperillieux/lifecycle` v0.2.0 (with `concurrency` v0.2.0), `github.com/godbus/dbus/v5` and `golang.org/x/sys` only. | `go.mod`; `TestRepositoryReleaseContract`. |
| NFR-SYSD-04 | Minimum Go version 1.25; no `replace` directives; no committed `go.work`. | `TestRepositoryReleaseContract`, `TestContinuousIntegrationReleaseContract`; CI matrix `1.25.x`, `oldstable`, `stable`. |
| NFR-SYSD-05 | Privacy: the library never logs; diagnostic packs never contain environment values, command arguments, credentials, arbitrary journal fields or reader error text; systemd's `NOTIFY_SOCKET`, `WATCHDOG_*` and `LISTEN_*` variables are unset after reading so child processes do not inherit them. | `TestCollectRejectsUnsafePropertiesWithoutLeakingValues`, `TestCollectReportsManagerAndJournalFailuresWithoutUnsafeErrorTextInPack`, `TestDisabledClientIsANoopAndScrubsNotifySocket`, `TestFromEnvironmentWithoutListenPIDReturnsEmptyAndScrubs`; code review. |
| NFR-SYSD-06 | Ownership: every failure path closes the descriptors and connections it created, and the caller keeps ownership of everything it passed in unless a function documents otherwise. | `TestDuplicateCleansUpPartialCopiesOnFailure`, `TestFromEnvironmentCleansUpPartialDuplicates`, `TestAdoptHonorsCancellationAndCleansDuplicates`, `TestStartTransientSendsFailModeAndCleansBusOwnedDescriptors`, `TestNewClosesConnectionWhenSubscriptionFails`. |

## 6. API sketch

```go
package systemd

type UnitName string
func NewUnitName(string) (UnitName, error)
func (UnitName) Validate() error
func (UnitName) ValidateConcrete() error
type Directive struct { Key, Value string }
type Section struct { Name string; Directives []Directive }
type Unit struct { Name UnitName; Sections []Section }
func NewDirective(key, value string) (Directive, error)
func NewSection(name string, directives ...Directive) (Section, error)
func NewUnit(name UnitName, sections ...Section) (Unit, error)
func Render(io.Writer, Unit) error
func EscapeUnitNameComponent(string) (string, error)
func EscapeSpecifierPercents(string) (string, error)

type UnitProperties struct { Description string; Slice UnitName
	MemoryMaxBytes *uint64; CPUQuotaPerSecond *time.Duration
	After, Wants, Requires []UnitName }
type ServiceProperties struct { UnitProperties; ExecStart []ExecCommand
	Environment map[string]string; WorkingDirectory, User, Group string
	Restart RestartPolicy; TimeoutStart, TimeoutStop *time.Duration
	FileDescriptorStoreMax *uint32; FileDescriptors []FileDescriptor }
type ScopeProperties struct { UnitProperties; PIDs []int }
type TransientUnit struct { Name UnitName; Service *ServiceProperties; Scope *ScopeProperties }
func NewTransientService(UnitName, ServiceProperties) (TransientUnit, error)
func NewTransientScope(UnitName, ScopeProperties) (TransientUnit, error)

type Manager interface {
	Close() error
	Reload(context.Context) error
	Enable(context.Context, UnitName) error
	Disable(context.Context, UnitName) error
	Start(context.Context, UnitName, JobMode) (Job, error)
	Stop(context.Context, UnitName, JobMode) (Job, error)
	Restart(context.Context, UnitName, JobMode) (Job, error)
	State(context.Context, UnitName) (UnitState, error)
	StartTransient(context.Context, TransientUnit) (Job, error)
	Wait(context.Context, Job) (JobResult, error)
}

package dbus
func New(Connector) (systemd.Manager, error)
func NewWithBus(Bus) (systemd.Manager, error)
func ConnectSystemBus() (Bus, error)

package notify
func New(Dialer, Environment) (*Client, error)
func NewSystem() (*Client, error)
func (*Client) Ready() error // also Reloading, Stopping, Status, MainPID, Watchdog
func (*Client) RunWatchdog(context.Context, Clock) error

package journal
func New() (*Writer, error)
func NewWriter(io.Writer) (*Writer, error)
func (*Writer) Send(...Field) error
func (*Writer) Write([]byte) (int, error)

package custody
func Adopt(Operations, []Descriptor) (*Set, error)
func Duplicate(Operations, []Descriptor) (*Set, error)

package activation
func FromEnvironment(Environment, int, custody.Operations) (*Listeners, error)
func FromSystem() (*Listeners, error)

package handoff
func NewExporter() *Exporter
func (*Exporter) Export(context.Context, Snapshot) (lifecyclehandoff.Artifact, error)
func NewAdopter(StateReader, DescriptorOperations) (*Adopter, error)
func (*Adopter) Adopt(context.Context, lifecyclehandoff.Artifact) (*Adoption, error)

package diagnostics
func NewAdapter(ManagerReader, JournalReader) (*Adapter, error)
func (*Adapter) Collect(context.Context, systemd.UnitName) (Pack, error)
```

## 7. Acceptance criteria

| Criterion | Requirement(s) | Test(s) |
|---|---|---|
| Unit-name forms, suffixes, limits and concrete names | FR-SYSD-01 | `TestNewUnitNameAcceptsSystemdUnitForms`, `TestNewUnitNameAcceptsRecognizedSuffixes`, `TestNewUnitNameRejectsInvalidNames`, `TestNewUnitNameEnforcesSystemdByteLimit`, `TestUnitNameConcreteContextRejectsTemplates` |
| Directives, sections and units | FR-SYSD-02 | `TestNewDirectiveAcceptsEmptyAndMaximumValues`, `TestNewDirectiveRejectsInvalidKeys`, `TestNewDirectiveRejectsUnsafeValues`, `TestNewSectionValidatesNameAndDirectives`, `TestNewUnitRejectsMissingAndDuplicateSections` |
| Escaping helpers | FR-SYSD-03 | `TestEscapeUnitNameComponentHasNarrowByteSemantics`, `TestEscapeSpecifierPercentsOnlyDoublesPercents` |
| Deterministic rendering | FR-SYSD-04 | `TestRenderSortsSectionsAndPreservesDirectiveOrder`, `TestRenderUsesLexicalMiddleSectionOrder`, `TestRenderRejectsInvalidDirectValuesBeforeWriting`, `TestRenderPropagatesWriterErrors`, `TestRenderRejectsShortWrites` |
| Transient service and shared properties | FR-SYSD-05 | `TestServicePropertiesRequireExecStart`, `TestServicePropertiesValidateSupportedFields`, `TestServicePropertiesRejectInvalidFields`, `TestServicePropertiesAcceptRootSliceAndRepeatedDescriptorNames`, `TestServicePropertiesRejectInvalidUserAndGroupNames`, `TestFileDescriptorBoundariesMatchSystemdTransport`, `TestDescriptorPropertiesAreServiceOnly` |
| Scopes, unit kinds and ownership | FR-SYSD-06 | `TestScopePropertiesRequirePositivePIDs`, `TestTransientUnitRequiresMatchingSingleKind`, `TestTransientServiceOwnsProperties` |
| Manager value types and errors | FR-SYSD-07 | `TestJobModeValidation`, `TestUnitStateValidation`, `TestJobAndResultValidation`, `TestStableManagerErrors`, `TestManagerContractIsImplementable` |
| Manager contract | FR-SYSD-08, NFR-SYSD-01 | `TestManagerConformance`, `TestCanceledContextPrecedesValidationClosedStateAndTransport`, `TestCloseUnblocksPendingWaiter` |
| D-Bus construction and ownership | FR-SYSD-09, NFR-SYSD-06 | `TestNewSubscribesToJobCompletionAndOwnsConnection`, `TestNewUsesConnector`, `TestNewClosesConnectionWhenSubscriptionFails` |
| D-Bus method mapping and errors | FR-SYSD-10 | `TestManagerMapsPortableOperationsToSystemdMethods`, `TestManagerStateReadsUnitProperties`, `TestUnknownObjectMapsToUnitNotFound` |
| Transient unit encoding and descriptors | FR-SYSD-11, NFR-SYSD-06 | `TestStartTransientSendsFailModeAndCleansBusOwnedDescriptors`, `TestEncodeTransientServiceUsesExactSystemdPropertyShapes`, `TestEncodeTransientScopeUsesUnsignedProcessIDs`, `TestEncodeTransientOmitsUnsetOptionalProperties`, `TestWirePropertiesHaveSystemdDBusSignatures` |
| Job completion matching | FR-SYSD-12 | `TestWaitMatchesOnlyTheRequestedJobAndRetainsResults`, `TestWaitRejectsJobRemovedWithMismatchedObjectPath`, `TestSignalStreamClosureMakesManagerTerminal` |
| godbus transport | FR-SYSD-13 | `TestGodBusCallsWithWireValuesAndUnwrapsReply`, `TestGodBusSubscriptionConvertsAndStopsSignals`, `TestWireConversionUnwrapsPathsAndVariants`, `TestGodBusPreservesRemoteErrorNames`, `TestGodBusErrorPreservesNameAndCause` |
| Notify client setup | FR-SYSD-14, NFR-SYSD-05 | `TestClientNormalizesAbstractSocketAddress`, `TestClientRejectsInvalidSocketAddressesAndStillScrubsEnvironment`, `TestDisabledClientIsANoopAndScrubsNotifySocket`, `TestNewClosesDatagramWhenEnvironmentScrubbingFails`, `TestNewRejectsMissingDialedDatagramAfterScrubbing`, `TestNewSystemSendsARealUnixDatagram`, `TestNewSystemReportsUnsupportedPlatform` |
| Notify messages and close | FR-SYSD-15 | `TestClientSendsExactSystemdDatagrams`, `TestReloadingClockFailureDoesNotSendADatagram`, `TestClientRejectsMultilineOrInvalidStatusWithoutWriting`, `TestClientRejectsInvalidMainPID`, `TestClientReportsShortDatagramWrites`, `TestClientCloseIsIdempotent`, `TestClientCloseInterruptsBlockedWrite` |
| Watchdog | FR-SYSD-16 | `TestRunWatchdogUsesMatchingPIDAndHalfInterval`, `TestRunWatchdogAllowsMissingPIDAndReturnsWriteFailure`, `TestRunWatchdogDisablesForMismatchedPIDAndScrubsEnvironment`, `TestRunWatchdogRejectsInvalidEnvironmentAndAlwaysScrubs`, `TestRunWatchdogWithoutConfigurationIsDisabledAndScrubbed`, `TestRunWatchdogStopsImmediatelyForCanceledContext`, `TestRunWatchdogCancellationInterruptsBlockedWrite` |
| Journal encoding and bounds | FR-SYSD-17 | `TestWriterEncodesStructuredFieldsInOrder`, `TestWriterUsesNativeBinaryEncodingForNewlines`, `TestWriterPreservesNULInSimpleFieldEncoding`, `TestWriterImplementsIOWriterAsMESSAGE`, `TestWriterRejectsInvalidFieldNamesWithoutWriting`, `TestWriterAcceptsMaximumSizedBinaryField`, `TestWriterAcceptsDocumentedUserFieldAlphabet`, `TestWriterEnforcesFieldAndEntrySizeBounds`, `TestWriterRejectsEmptyEntryAndNilSink` |
| Journal writer lifecycle | FR-SYSD-18, NFR-SYSD-01 | `TestWriterReportsShortDatagramWrites`, `TestWriterCloseIsIdempotentAndPreventsFurtherWrites`, `TestWriterCloseInterruptsBlockedSend`, `TestWriterCloseSharesOneStoredResultWithEveryCaller`, `TestWriterSerializesConcurrentEntriesAsWholeDatagrams`, `TestNativeWriterSendsExactMaximumDatagram`, `TestNewReportsUnsupportedPlatform` |
| Descriptor custody | FR-SYSD-19, NFR-SYSD-06 | `TestAdoptTakesOwnershipOnlyAfterValidation`, `TestAdoptRejectsInvalidDescriptorsWithoutTakingOwnership`, `TestAdoptAcceptsEmptyDescriptorName`, `TestDuplicateCreatesCloexecOwnedCopies`, `TestSetDuplicateCreatesIndependentCustody`, `TestDuplicateCleansUpPartialCopiesOnFailure`, `TestDuplicateJoinsPartialCleanupFailure`, `TestDuplicateClosesRepeatedResultOnlyOnce`, `TestDuplicateNeverTakesOwnershipOfAReportedSourceDescriptor`, `TestCloseAttemptsEveryDescriptorAndJoinsFailures`, `TestSetCloseIsSafeUnderConcurrency`, `TestCustodyRequiresDescriptorOperations`, `TestSystemOperationsDuplicatesWithCloseOnExec`, `TestSystemOperationsReportsUnsupportedPlatform` |
| Socket-activation parsing | FR-SYSD-20, NFR-SYSD-05 | `TestFromEnvironmentDuplicatesMatchingNamedDescriptorsBeforeTransfer`, `TestFromEnvironmentUsesUnknownForMissingNames`, `TestFromEnvironmentIgnoresVariablesForAnotherProcess`, `TestFromEnvironmentWithoutListenPIDReturnsEmptyAndScrubs`, `TestFromEnvironmentMatchingPIDWithoutFDsReturnsEmpty`, `TestFromEnvironmentIgnoresNamesWithoutDescriptors`, `TestFromEnvironmentAcceptsEmptyDescriptorNames`, `TestFromEnvironmentWithIdentityValidatesPIDFDID`, `TestFromEnvironmentStrictlyValidatesPIDCountAndNames`, `TestFromEnvironmentCleansUpPartialDuplicates`, `TestFromEnvironmentCleansUpDuplicatesWhenScrubbingFails`, `TestListenersDuplicateCreatesIndependentOwnership`, `TestFromEnvironmentRejectsInvalidDependenciesAndScrubs`, `TestListenEnvironmentKeysRemainStable` |
| Socket activation from the host | FR-SYSD-21 | `TestFromSystemConsumesInheritedDescriptor`, `TestFromSystemCleansAcceptedSourcesAfterTransferFailure`, `TestFromSystemDoesNotCloseSourcesBeforeValidation`, `TestFromSystemReportsUnsupportedPlatform` |
| Handoff export | FR-SYSD-22 | `TestExportProducesCanonicalStateOnlyArtifact`, `TestExportRejectsInvalidSnapshotsAndCanceledContexts` |
| Handoff adoption | FR-SYSD-23, NFR-SYSD-06 | `TestAdoptValidatesLiveStateAndOwnsIndependentDescriptors`, `TestAdoptRejectsInvalidEnvelopeBeforeSideEffects`, `TestAdoptRejectsLiveUnitAndDescriptorMismatches`, `TestAdoptHonorsCancellationAndCleansDuplicates`, `TestAdoptionCloseIsConcurrentIdempotentAndSharesResult`, `TestNewAdopterRejectsNilCollaborators` |
| Diagnostic collection and validation | FR-SYSD-24, NFR-SYSD-05 | `TestCollectProducesSafeCanonicalRedactedPack`, `TestCollectRejectsUnsafePropertiesWithoutLeakingValues`, `TestCollectReportsManagerAndJournalFailuresWithoutUnsafeErrorTextInPack`, `TestCollectRejectsInvalidManagerSnapshotsBeforeReadingJournal`, `TestCollectHonorsCancellationBetweenReaders`, `TestNewAdapterRejectsNilReaders`, `TestAdapterIsSafeForConcurrentCollection` |
| Credential redaction | FR-SYSD-25 | `TestCollectRedactsStructuredAndCommandStyleCredentials`, `TestRedactSecretsBoundsEmbeddedHeaderValues`, `TestRedactSecretsBoundsTopLevelAndProxyHeaderValues`, `TestRedactSecretsPreservesUnenclosedAssignmentSuffix`, `TestRedactSecretsBoundsMultipartAssignmentValues` |
| Pack bounds | FR-SYSD-26 | `TestCollectEnforcesCountFieldAndAggregateBounds` |
| Go floor, sibling versions and CI gates | NFR-SYSD-02, NFR-SYSD-03, NFR-SYSD-04 | `TestRepositoryReleaseContract`, `TestContinuousIntegrationReleaseContract` |

## 8. Source references

- systemd's D-Bus interface (`org.freedesktop.systemd1(5)`): manager
  methods, property names and signatures, `JobRemoved`.
- `sd_notify(3)` and `sd_watchdog_enabled(3)`: notification messages and
  watchdog variables.
- `sd_listen_fds(3)`: `LISTEN_PID`, `LISTEN_FDS`, `LISTEN_FDNAMES` and
  `LISTEN_PIDFDID`.
- The Journal Native Protocol: field names and the binary value encoding.
- `systemd.unit(5)` and `systemd-escape(1)`: unit-name forms, suffixes and
  escaping.

## 9. Open questions

- Q1 Should the `Manager` conformance suite in `internal/conformance` become
  public for implementers outside this module?
- Q2 `handoff.MediaType` is still
  `application/vnd.justusschock.systemd-handoff+json`. Should the first
  public release rename it to the `justusperillieux` namespace, as the
  executor module did for its process reference, accepting that artifacts
  exported by earlier builds can no longer be adopted?
- Q3 Root-package validation errors (`UnitState`, `Job`, `JobResult`,
  transient properties) wrap only their own sentinel and format the inner
  cause with `%v`, while the sub-packages wrap both with `%w`. Should the
  inner sentinels (for example `ErrInvalidUnitName`) become reachable with
  `errors.Is`?
- Q4 Should `journal` implement journald's sealed-memfd fallback for entries
  larger than 64 KiB?
