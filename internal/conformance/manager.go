// Package conformance provides a reusable behavioral suite for Manager
// implementations.
package conformance

import (
	"context"
	"errors"
	"testing"

	systemd "github.com/justusschock/go-systemd"
)

// Harness provides isolated manager state for one conformance subtest.
type Harness interface {
	Manager() systemd.Manager
	ExistingUnit() systemd.UnitName
	MissingUnit() systemd.UnitName
	TransientUnit() systemd.TransientUnit
	Enabled(systemd.UnitName) bool
}

// Factory constructs a fresh harness for one conformance subtest.
type Factory func(*testing.T) Harness

// TestManager runs the portable Manager behavioral contract. Implementations
// call it from adapter tests with an isolated fake or real systemd fixture.
func TestManager(t *testing.T, factory Factory) {
	t.Helper()

	t.Run("reload and canceled context", func(t *testing.T) {
		harness := factory(t)
		if err := harness.Manager().Reload(context.Background()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := harness.Manager().Reload(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Reload(canceled) = %v, want %v", err, context.Canceled)
		}
	})

	t.Run("enable and disable", func(t *testing.T) {
		harness := factory(t)
		name := harness.ExistingUnit()
		if err := harness.Manager().Enable(context.Background(), name); err != nil {
			t.Fatal(err)
		}
		if !harness.Enabled(name) {
			t.Fatal("unit was not enabled")
		}
		if err := harness.Manager().Disable(context.Background(), name); err != nil {
			t.Fatal(err)
		}
		if harness.Enabled(name) {
			t.Fatal("unit remained enabled")
		}
	})

	t.Run("start and wait", func(t *testing.T) {
		harness := factory(t)
		job, err := harness.Manager().Start(context.Background(), harness.ExistingUnit(), systemd.JobModeReplace)
		if err != nil {
			t.Fatal(err)
		}
		result, err := harness.Manager().Wait(context.Background(), job)
		if err != nil {
			t.Fatal(err)
		}
		if result.Job != job || result.Outcome != systemd.JobOutcomeDone {
			t.Fatalf("Wait() = %#v, want job %#v done", result, job)
		}
	})

	t.Run("state and absent unit", func(t *testing.T) {
		harness := factory(t)
		state, err := harness.Manager().State(context.Background(), harness.ExistingUnit())
		if err != nil {
			t.Fatal(err)
		}
		if err := state.Validate(); err != nil {
			t.Fatalf("State() returned invalid state: %v", err)
		}
		if _, err := harness.Manager().State(context.Background(), harness.MissingUnit()); !errors.Is(err, systemd.ErrUnitNotFound) {
			t.Fatalf("State(missing) = %v, want %v", err, systemd.ErrUnitNotFound)
		}
	})

	t.Run("transient start is idempotent", func(t *testing.T) {
		harness := factory(t)
		first, err := harness.Manager().StartTransient(context.Background(), harness.TransientUnit())
		if err != nil {
			t.Fatal(err)
		}
		second, err := harness.Manager().StartTransient(context.Background(), harness.TransientUnit())
		if err != nil {
			t.Fatal(err)
		}
		if first.Unit != second.Unit {
			t.Fatalf("transient units differ: %q and %q", first.Unit, second.Unit)
		}
	})
}
