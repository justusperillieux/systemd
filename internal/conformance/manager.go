// Package conformance provides a reusable behavioral suite for Manager
// implementations.
package conformance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	systemd "github.com/justusperillieux/systemd"
)

// Harness provides isolated manager state for one conformance subtest.
// Manager must return the same manager for the lifetime of the harness.
type Harness interface {
	Manager() systemd.Manager
	ExistingUnit() systemd.UnitName
	MissingUnit() systemd.UnitName
	TransientUnit() systemd.TransientUnit
	Enabled(systemd.UnitName) bool
	// ReloadCalls reports observed calls to the underlying daemon reload
	// operation, not calls rejected by Manager before reaching its transport.
	ReloadCalls() uint64
	// PendingJob returns a valid registered job that will remain incomplete
	// until the harness observes Manager.Close.
	PendingJob() systemd.Job
	// AwaitWaiter blocks until Manager.Wait has registered a waiter for job.
	AwaitWaiter(context.Context, systemd.Job) error
}

// Factory constructs a fresh harness for one conformance subtest.
type Factory func(*testing.T) Harness

// TestManager runs the portable Manager behavioral contract. Implementations
// call it from adapter tests with an isolated fake or real systemd fixture.
func TestManager(t *testing.T, factory Factory) {
	t.Helper()

	t.Run("reload and canceled context", func(t *testing.T) {
		harness := newHarness(t, factory)
		reloadCalls := harness.ReloadCalls()
		if err := harness.Manager().Reload(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := harness.ReloadCalls(); got != reloadCalls+1 {
			t.Fatalf("Reload() changed daemon calls from %d to %d, want exactly one call", reloadCalls, got)
		}
		reloadCalls++
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := harness.Manager().Reload(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Reload(canceled) = %v, want %v", err, context.Canceled)
		}
		if got := harness.ReloadCalls(); got != reloadCalls {
			t.Fatalf("Reload(canceled) changed daemon calls from %d to %d", reloadCalls, got)
		}
	})

	t.Run("enable and disable", func(t *testing.T) {
		harness := newHarness(t, factory)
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

	t.Run("start stop and restart", func(t *testing.T) {
		operations := []struct {
			name string
			run  func(systemd.Manager, context.Context, systemd.UnitName) (systemd.Job, error)
		}{
			{name: "start", run: func(manager systemd.Manager, ctx context.Context, name systemd.UnitName) (systemd.Job, error) {
				return manager.Start(ctx, name, systemd.JobModeReplace)
			}},
			{name: "stop", run: func(manager systemd.Manager, ctx context.Context, name systemd.UnitName) (systemd.Job, error) {
				return manager.Stop(ctx, name, systemd.JobModeReplace)
			}},
			{name: "restart", run: func(manager systemd.Manager, ctx context.Context, name systemd.UnitName) (systemd.Job, error) {
				return manager.Restart(ctx, name, systemd.JobModeReplace)
			}},
		}
		for _, operation := range operations {
			t.Run(operation.name, func(t *testing.T) {
				harness := newHarness(t, factory)
				job, err := operation.run(harness.Manager(), context.Background(), harness.ExistingUnit())
				if err != nil {
					t.Fatal(err)
				}
				assertDone(t, harness.Manager(), job)
			})
		}
	})

	t.Run("state and absent unit", func(t *testing.T) {
		harness := newHarness(t, factory)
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

	t.Run("transient name conflict is explicit", func(t *testing.T) {
		harness := newHarness(t, factory)
		unit := harness.TransientUnit()
		_, err := harness.Manager().StartTransient(context.Background(), unit)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := harness.Manager().StartTransient(context.Background(), unit); !errors.Is(err, systemd.ErrUnitExists) {
			t.Fatalf("StartTransient(equal) = %v, want %v", err, systemd.ErrUnitExists)
		}
		conflict := unit.Clone()
		if conflict.Service != nil {
			conflict.Service.Description += " conflicting"
		} else {
			conflict.Scope.PIDs = append(conflict.Scope.PIDs, conflict.Scope.PIDs[0]+1)
		}
		if _, err := harness.Manager().StartTransient(context.Background(), conflict); !errors.Is(err, systemd.ErrUnitExists) {
			t.Fatalf("StartTransient(conflicting) = %v, want %v", err, systemd.ErrUnitExists)
		}
	})

	t.Run("wait cancellation does not consume completion", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		job, err := manager.Start(context.Background(), harness.ExistingUnit(), systemd.JobModeReplace)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := manager.Wait(ctx, job); !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait(canceled) = %v, want %v", err, context.Canceled)
		}
		first := assertDone(t, manager, job)
		second := assertDone(t, manager, job)
		if first != second {
			t.Fatalf("late Wait results differ: %#v and %#v", first, second)
		}
	})

	t.Run("concurrent waiters share completion", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		job, err := manager.Start(context.Background(), harness.ExistingUnit(), systemd.JobModeReplace)
		if err != nil {
			t.Fatal(err)
		}
		const waiters = 8
		results := make(chan systemd.JobResult, waiters)
		errorsCh := make(chan error, waiters)
		var group sync.WaitGroup
		for range waiters {
			group.Add(1)
			go func() {
				defer group.Done()
				result, err := manager.Wait(context.Background(), job)
				results <- result
				errorsCh <- err
			}()
		}
		group.Wait()
		close(results)
		close(errorsCh)
		for err := range errorsCh {
			if err != nil {
				t.Fatal(err)
			}
		}
		for result := range results {
			if result.Job != job || result.Outcome != systemd.JobOutcomeDone {
				t.Fatalf("Wait() = %#v, want job %#v done", result, job)
			}
		}
	})

	t.Run("already canceled operations have no side effects", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		name := harness.ExistingUnit()
		unit := harness.TransientUnit()
		stateBefore, err := manager.State(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		checks := []struct {
			name string
			run  func() error
		}{
			{name: "enable", run: func() error { return manager.Enable(ctx, name) }},
			{name: "disable", run: func() error { return manager.Disable(ctx, name) }},
			{name: "start", run: func() error { _, err := manager.Start(ctx, name, systemd.JobModeReplace); return err }},
			{name: "stop", run: func() error { _, err := manager.Stop(ctx, name, systemd.JobModeReplace); return err }},
			{name: "restart", run: func() error { _, err := manager.Restart(ctx, name, systemd.JobModeReplace); return err }},
			{name: "state", run: func() error { _, err := manager.State(ctx, name); return err }},
			{name: "transient", run: func() error { _, err := manager.StartTransient(ctx, unit); return err }},
		}
		for _, check := range checks {
			t.Run(check.name, func(t *testing.T) {
				enabledBefore := harness.Enabled(name)
				if err := check.run(); !errors.Is(err, context.Canceled) {
					t.Fatalf("operation = %v, want %v", err, context.Canceled)
				}
				if got := harness.Enabled(name); got != enabledBefore {
					t.Fatalf("operation changed enabled state from %t to %t", enabledBefore, got)
				}
				stateAfter, err := manager.State(context.Background(), name)
				if err != nil {
					t.Fatal(err)
				}
				if stateAfter != stateBefore {
					t.Fatalf("operation changed unit state from %#v to %#v", stateBefore, stateAfter)
				}
			})
		}
		job, err := manager.StartTransient(context.Background(), unit)
		if err != nil {
			t.Fatalf("StartTransient(after canceled operation) = %v", err)
		}
		assertDone(t, manager, job)
	})

	t.Run("canceled context wins over validation", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		invalidName := systemd.UnitName("invalid")
		checks := []struct {
			name string
			run  func() error
		}{
			{name: "enable", run: func() error { return manager.Enable(ctx, invalidName) }},
			{name: "disable", run: func() error { return manager.Disable(ctx, invalidName) }},
			{name: "start", run: func() error { _, err := manager.Start(ctx, invalidName, ""); return err }},
			{name: "stop", run: func() error { _, err := manager.Stop(ctx, invalidName, ""); return err }},
			{name: "restart", run: func() error { _, err := manager.Restart(ctx, invalidName, ""); return err }},
			{name: "state", run: func() error { _, err := manager.State(ctx, invalidName); return err }},
			{name: "transient", run: func() error { _, err := manager.StartTransient(ctx, systemd.TransientUnit{}); return err }},
			{name: "wait", run: func() error { _, err := manager.Wait(ctx, systemd.Job{}); return err }},
		}
		for _, check := range checks {
			t.Run(check.name, func(t *testing.T) {
				if err := check.run(); !errors.Is(err, context.Canceled) {
					t.Fatalf("operation = %v, want %v", err, context.Canceled)
				}
			})
		}
	})

	t.Run("missing units and invalid job modes are stable", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		for _, operation := range []func() error{
			func() error {
				_, err := manager.Start(context.Background(), harness.MissingUnit(), systemd.JobModeReplace)
				return err
			},
			func() error {
				_, err := manager.Stop(context.Background(), harness.MissingUnit(), systemd.JobModeReplace)
				return err
			},
			func() error {
				_, err := manager.Restart(context.Background(), harness.MissingUnit(), systemd.JobModeReplace)
				return err
			},
		} {
			if err := operation(); !errors.Is(err, systemd.ErrUnitNotFound) {
				t.Fatalf("missing-unit operation = %v, want %v", err, systemd.ErrUnitNotFound)
			}
		}
		if _, err := manager.Start(context.Background(), harness.ExistingUnit(), ""); !errors.Is(err, systemd.ErrInvalidJobMode) {
			t.Fatalf("Start(invalid mode) = %v, want %v", err, systemd.ErrInvalidJobMode)
		}
	})

	t.Run("close is idempotent and terminal", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		job, err := manager.Start(context.Background(), harness.ExistingUnit(), systemd.JobModeReplace)
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.Close(); err != nil {
			t.Fatal(err)
		}
		if err := manager.Close(); err != nil {
			t.Fatalf("second Close() = %v", err)
		}
		name := harness.ExistingUnit()
		checks := []struct {
			name string
			run  func() error
		}{
			{name: "reload", run: func() error { return manager.Reload(context.Background()) }},
			{name: "enable", run: func() error { return manager.Enable(context.Background(), name) }},
			{name: "disable", run: func() error { return manager.Disable(context.Background(), name) }},
			{name: "start", run: func() error { _, err := manager.Start(context.Background(), name, systemd.JobModeReplace); return err }},
			{name: "stop", run: func() error { _, err := manager.Stop(context.Background(), name, systemd.JobModeReplace); return err }},
			{name: "restart", run: func() error {
				_, err := manager.Restart(context.Background(), name, systemd.JobModeReplace)
				return err
			}},
			{name: "state", run: func() error { _, err := manager.State(context.Background(), name); return err }},
			{name: "transient", run: func() error {
				_, err := manager.StartTransient(context.Background(), harness.TransientUnit())
				return err
			}},
			{name: "wait", run: func() error { _, err := manager.Wait(context.Background(), job); return err }},
		}
		for _, check := range checks {
			t.Run(check.name, func(t *testing.T) {
				if err := check.run(); !errors.Is(err, systemd.ErrManagerClosed) {
					t.Fatalf("operation after Close = %v, want %v", err, systemd.ErrManagerClosed)
				}
			})
		}
	})

	t.Run("canceled context wins after close", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		if err := manager.Close(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		invalidName := systemd.UnitName("invalid")
		checks := []struct {
			name string
			run  func() error
		}{
			{name: "reload", run: func() error { return manager.Reload(ctx) }},
			{name: "enable", run: func() error { return manager.Enable(ctx, invalidName) }},
			{name: "disable", run: func() error { return manager.Disable(ctx, invalidName) }},
			{name: "start", run: func() error { _, err := manager.Start(ctx, invalidName, ""); return err }},
			{name: "stop", run: func() error { _, err := manager.Stop(ctx, invalidName, ""); return err }},
			{name: "restart", run: func() error { _, err := manager.Restart(ctx, invalidName, ""); return err }},
			{name: "state", run: func() error { _, err := manager.State(ctx, invalidName); return err }},
			{name: "transient", run: func() error { _, err := manager.StartTransient(ctx, systemd.TransientUnit{}); return err }},
			{name: "wait", run: func() error { _, err := manager.Wait(ctx, systemd.Job{}); return err }},
		}
		for _, check := range checks {
			t.Run(check.name, func(t *testing.T) {
				if err := check.run(); !errors.Is(err, context.Canceled) {
					t.Fatalf("operation = %v, want %v", err, context.Canceled)
				}
			})
		}
	})

	t.Run("close unblocks an already pending waiter", func(t *testing.T) {
		harness := newHarness(t, factory)
		manager := harness.Manager()
		job := harness.PendingJob()
		if err := job.Validate(); err != nil {
			t.Fatalf("PendingJob() = %#v: %v", job, err)
		}
		waitResult := make(chan error, 1)
		go func() {
			_, err := manager.Wait(context.Background(), job)
			waitResult <- err
		}()

		waiterContext, cancelWaiter := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelWaiter()
		if err := harness.AwaitWaiter(waiterContext, job); err != nil {
			t.Fatalf("waiter did not block: %v", err)
		}
		if err := manager.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-waitResult:
			if !errors.Is(err, systemd.ErrManagerClosed) {
				t.Fatalf("Wait(unblocked by Close) = %v, want %v", err, systemd.ErrManagerClosed)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Close stranded a pending waiter")
		}
	})
}

func newHarness(t *testing.T, factory Factory) Harness {
	t.Helper()
	harness := factory(t)
	manager := harness.Manager()
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("Close() = %v", err)
		}
	})
	return harness
}

func assertDone(t *testing.T, manager systemd.Manager, job systemd.Job) systemd.JobResult {
	t.Helper()
	result, err := manager.Wait(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if result.Job != job || result.Outcome != systemd.JobOutcomeDone {
		t.Fatalf("Wait() = %#v, want job %#v done", result, job)
	}
	return result
}
