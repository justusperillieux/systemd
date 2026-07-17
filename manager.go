package systemd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var (
	// ErrInvalidJobMode reports an unsupported systemd job mode.
	ErrInvalidJobMode = errors.New("systemd: invalid job mode")
	// ErrInvalidJob reports an invalid job identifier.
	ErrInvalidJob = errors.New("systemd: invalid job")
	// ErrInvalidJobResult reports an invalid completed-job result.
	ErrInvalidJobResult = errors.New("systemd: invalid job result")
	// ErrInvalidState reports an invalid unit-state value.
	ErrInvalidState = errors.New("systemd: invalid unit state")
	// ErrUnitNotFound reports that systemd does not know the requested unit.
	ErrUnitNotFound = errors.New("systemd: unit not found")
	// ErrUnitExists reports that a transient unit name is already loaded.
	ErrUnitExists = errors.New("systemd: unit already exists")
	// ErrManagerClosed reports an operation attempted after Manager.Close.
	ErrManagerClosed = errors.New("systemd: manager closed")
	// ErrUnsupportedPlatform reports that a host integration is unavailable on
	// the current operating system.
	ErrUnsupportedPlatform = errors.New("systemd: unsupported platform")
)

// JobMode controls how systemd resolves a new job against queued jobs.
type JobMode string

const (
	JobModeReplace            JobMode = "replace"
	JobModeFail               JobMode = "fail"
	JobModeIsolate            JobMode = "isolate"
	JobModeIgnoreDependencies JobMode = "ignore-dependencies"
	JobModeIgnoreRequirements JobMode = "ignore-requirements"
)

// Validate checks whether mode is supported by the portable contract.
func (mode JobMode) Validate() error {
	switch mode {
	case JobModeReplace, JobModeFail, JobModeIsolate, JobModeIgnoreDependencies, JobModeIgnoreRequirements:
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrInvalidJobMode, mode)
	}
}

// LoadState describes whether systemd loaded a unit definition.
type LoadState string

const (
	LoadStateStub       LoadState = "stub"
	LoadStateLoaded     LoadState = "loaded"
	LoadStateNotFound   LoadState = "not-found"
	LoadStateBadSetting LoadState = "bad-setting"
	LoadStateError      LoadState = "error"
	LoadStateMerged     LoadState = "merged"
	LoadStateMasked     LoadState = "masked"
)

func (state LoadState) validate() error {
	return validateStateLabel(string(state))
}

// ActiveState describes the high-level runtime state of a unit.
type ActiveState string

const (
	ActiveStateActive       ActiveState = "active"
	ActiveStateReloading    ActiveState = "reloading"
	ActiveStateInactive     ActiveState = "inactive"
	ActiveStateFailed       ActiveState = "failed"
	ActiveStateActivating   ActiveState = "activating"
	ActiveStateDeactivating ActiveState = "deactivating"
	ActiveStateMaintenance  ActiveState = "maintenance"
	ActiveStateRefreshing   ActiveState = "refreshing"
)

func (state ActiveState) validate() error {
	return validateStateLabel(string(state))
}

// UnitState is a transport-neutral snapshot of one unit's state.
type UnitState struct {
	Name   UnitName
	Load   LoadState
	Active ActiveState
	Sub    string
}

// Validate checks the complete state snapshot.
func (state UnitState) Validate() error {
	if err := validateUnitName(string(state.Name)); err != nil {
		return fmt.Errorf("%w: name: %v", ErrInvalidState, err)
	}
	if err := state.Load.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidState, err)
	}
	if err := state.Active.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidState, err)
	}
	if err := validateStateLabel(state.Sub); err != nil {
		return fmt.Errorf("%w: sub state: %v", ErrInvalidState, err)
	}
	return nil
}

// Job is the stable, transport-neutral identity of a queued systemd job.
type Job struct {
	ID   uint32
	Unit UnitName
}

// Validate checks the job identity.
func (job Job) Validate() error {
	if job.ID == 0 {
		return fmt.Errorf("%w: zero ID", ErrInvalidJob)
	}
	if err := validateUnitName(string(job.Unit)); err != nil {
		return fmt.Errorf("%w: unit: %v", ErrInvalidJob, err)
	}
	return nil
}

// JobOutcome is systemd's terminal disposition for a job.
type JobOutcome string

const (
	JobOutcomeDone        JobOutcome = "done"
	JobOutcomeCanceled    JobOutcome = "canceled"
	JobOutcomeTimeout     JobOutcome = "timeout"
	JobOutcomeFailed      JobOutcome = "failed"
	JobOutcomeDependency  JobOutcome = "dependency"
	JobOutcomeSkipped     JobOutcome = "skipped"
	JobOutcomeInvalid     JobOutcome = "invalid"
	JobOutcomeAssert      JobOutcome = "assert"
	JobOutcomeUnsupported JobOutcome = "unsupported"
	JobOutcomeCollected   JobOutcome = "collected"
	JobOutcomeOnce        JobOutcome = "once"
	JobOutcomeFrozen      JobOutcome = "frozen"
	JobOutcomeConcurrency JobOutcome = "concurrency"
)

func (outcome JobOutcome) validate() error {
	return validateStateLabel(string(outcome))
}

// JobResult reports the terminal outcome of one job.
type JobResult struct {
	Job     Job
	Outcome JobOutcome
}

// Validate checks the job and terminal outcome.
func (result JobResult) Validate() error {
	if err := result.Job.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidJobResult, err)
	}
	if err := result.Outcome.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidJobResult, err)
	}
	return nil
}

// Manager controls persistent and transient systemd units and is safe for
// concurrent use. Methods other than Close check an already-canceled context
// before validation, manager state, or side effects. Start, Stop, and Restart
// accept concrete unit names only.
//
// Wait retains each terminal result until Close, so concurrent and late
// waiters receive the same value. Canceling a waiter does not consume the
// result or cancel the underlying systemd job. StartTransient returns
// ErrUnitExists whenever its name is already loaded, regardless of whether the
// supplied definition is equivalent.
//
// Close is idempotent, releases signal subscriptions, discards retained job
// results, and unblocks pending waiters with ErrManagerClosed. Repeated calls
// return the first close result. Every other operation with a live context
// returns ErrManagerClosed after Close.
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

func validateStateLabel(value string) error {
	if value == "" {
		return errors.New("empty value")
	}
	if len(value) > MaxUnitNameBytes {
		return fmt.Errorf("value exceeds %d bytes", MaxUnitNameBytes)
	}
	if !utf8.ValidString(value) {
		return errors.New("value is not valid UTF-8")
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return errors.New("value contains NUL or newline")
	}
	return nil
}
