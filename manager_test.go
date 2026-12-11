package systemd

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type contractManager struct{}

func (contractManager) Close() error                                            { return nil }
func (contractManager) Reload(context.Context) error                            { return nil }
func (contractManager) Enable(context.Context, UnitName) error                  { return nil }
func (contractManager) Disable(context.Context, UnitName) error                 { return nil }
func (contractManager) Start(context.Context, UnitName, JobMode) (Job, error)   { return Job{}, nil }
func (contractManager) Stop(context.Context, UnitName, JobMode) (Job, error)    { return Job{}, nil }
func (contractManager) Restart(context.Context, UnitName, JobMode) (Job, error) { return Job{}, nil }
func (contractManager) State(context.Context, UnitName) (UnitState, error)      { return UnitState{}, nil }
func (contractManager) StartTransient(context.Context, TransientUnit) (Job, error) {
	return Job{}, nil
}
func (contractManager) Wait(context.Context, Job) (JobResult, error) { return JobResult{}, nil }

// FR-SYSD-07
func TestManagerContractIsImplementable(t *testing.T) {
	t.Parallel()
	var _ Manager = contractManager{}
}

// FR-SYSD-07
func TestJobModeValidation(t *testing.T) {
	t.Parallel()

	for _, mode := range []JobMode{JobModeReplace, JobModeFail, JobModeIsolate, JobModeIgnoreDependencies, JobModeIgnoreRequirements} {
		if err := mode.Validate(); err != nil {
			t.Fatalf("JobMode(%q).Validate() = %v", mode, err)
		}
	}
	for _, mode := range []JobMode{"", "replace\n", "unknown"} {
		if err := mode.Validate(); !errors.Is(err, ErrInvalidJobMode) {
			t.Fatalf("JobMode(%q).Validate() = %v, want %v", mode, err, ErrInvalidJobMode)
		}
	}
}

// FR-SYSD-07
func TestUnitStateValidation(t *testing.T) {
	t.Parallel()

	for _, load := range []LoadState{
		LoadStateStub,
		LoadStateLoaded,
		LoadStateNotFound,
		LoadStateBadSetting,
		LoadStateError,
		LoadStateMerged,
		LoadStateMasked,
	} {
		state := UnitState{Name: UnitName("demo.service"), Load: load, Active: ActiveStateActive, Sub: "running"}
		if err := state.Validate(); err != nil {
			t.Fatalf("UnitState(load=%q).Validate() = %v", load, err)
		}
	}

	valid := UnitState{Name: UnitName("demo.service"), Load: LoadStateLoaded, Active: ActiveStateActive, Sub: "running"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	forwardCompatible := UnitState{Name: valid.Name, Load: "future-load-state", Active: "future-active-state", Sub: "future-sub-state"}
	if err := forwardCompatible.Validate(); err != nil {
		t.Fatalf("Validate() rejected safe future state: %v", err)
	}

	tests := map[string]UnitState{
		"name":                 {Name: UnitName("unsafe"), Load: LoadStateLoaded, Active: ActiveStateActive, Sub: "running"},
		"template name":        {Name: UnitName("demo@.service"), Load: valid.Load, Active: valid.Active, Sub: valid.Sub},
		"unsupported instance": {Name: UnitName("demo@blue.scope"), Load: valid.Load, Active: valid.Active, Sub: valid.Sub},
		"load":                 {Name: valid.Name, Load: "", Active: valid.Active, Sub: valid.Sub},
		"active":               {Name: valid.Name, Load: valid.Load, Active: "bad\nstate", Sub: valid.Sub},
		"sub":                  {Name: valid.Name, Load: valid.Load, Active: valid.Active, Sub: "bad\nstate"},
	}
	for name, state := range tests {
		t.Run(name, func(t *testing.T) {
			if err := state.Validate(); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("Validate() = %v, want %v", err, ErrInvalidState)
			}
		})
	}
}

// FR-SYSD-07
func TestJobAndResultValidation(t *testing.T) {
	t.Parallel()

	if got := reflect.TypeOf(Job{}.ID); got != reflect.TypeFor[uint32]() {
		t.Fatalf("Job.ID type = %v, want uint32", got)
	}
	job := Job{ID: 42, Unit: UnitName("demo.service")}
	if err := job.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []Job{
		{},
		{ID: 42, Unit: UnitName("invalid")},
		{ID: 42, Unit: UnitName("demo@.service")},
		{ID: 42, Unit: UnitName("demo@blue.scope")},
	} {
		if err := invalid.Validate(); !errors.Is(err, ErrInvalidJob) {
			t.Fatalf("Job(%#v).Validate() = %v, want %v", invalid, err, ErrInvalidJob)
		}
	}

	for _, outcome := range []JobOutcome{
		JobOutcomeDone,
		JobOutcomeCanceled,
		JobOutcomeTimeout,
		JobOutcomeFailed,
		JobOutcomeDependency,
		JobOutcomeSkipped,
		JobOutcomeInvalid,
		JobOutcomeAssert,
		JobOutcomeUnsupported,
		JobOutcomeCollected,
		JobOutcomeOnce,
		JobOutcomeFrozen,
		JobOutcomeConcurrency,
		"future-outcome",
	} {
		result := JobResult{Job: job, Outcome: outcome}
		if err := result.Validate(); err != nil {
			t.Fatalf("JobResult(%q).Validate() = %v", outcome, err)
		}
	}
	for _, result := range []JobResult{
		{Job: Job{}, Outcome: JobOutcomeDone},
		{Job: job, Outcome: "bad\noutcome"},
	} {
		if err := result.Validate(); !errors.Is(err, ErrInvalidJobResult) {
			t.Fatalf("JobResult(%#v).Validate() = %v, want %v", result, err, ErrInvalidJobResult)
		}
	}
}

// FR-SYSD-07
func TestStableManagerErrors(t *testing.T) {
	t.Parallel()

	for name, err := range map[string]error{
		"invalid job mode":   ErrInvalidJobMode,
		"invalid job":        ErrInvalidJob,
		"invalid job result": ErrInvalidJobResult,
		"invalid state":      ErrInvalidState,
		"invalid properties": ErrInvalidProperties,
		"unit not found":     ErrUnitNotFound,
		"unit exists":        ErrUnitExists,
		"manager closed":     ErrManagerClosed,
		"unsupported":        ErrUnsupportedPlatform,
	} {
		if err == nil || err.Error() == "" {
			t.Fatalf("%s error is not stable", name)
		}
	}
}
