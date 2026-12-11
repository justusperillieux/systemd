package dbus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	systemd "github.com/justusperillieux/systemd"
	"github.com/justusperillieux/systemd/internal/conformance"
)

// FR-SYSD-08, NFR-SYSD-01
func TestManagerConformance(t *testing.T) {
	conformance.TestManager(t, newConformanceHarness)
}

type conformanceHarness struct {
	manager *managerImpl
	bus     *conformanceBus
}

func newConformanceHarness(t *testing.T) conformance.Harness {
	t.Helper()
	bus := newConformanceBus()
	portable, err := NewWithBus(bus)
	if err != nil {
		t.Fatal(err)
	}
	manager := portable.(*managerImpl)
	bus.manager = manager
	return &conformanceHarness{manager: manager, bus: bus}
}

func (harness *conformanceHarness) Manager() systemd.Manager {
	return harness.manager
}

func (harness *conformanceHarness) ExistingUnit() systemd.UnitName {
	return "demo.service"
}

func (harness *conformanceHarness) MissingUnit() systemd.UnitName {
	return "missing.service"
}

func (harness *conformanceHarness) TransientUnit() systemd.TransientUnit {
	unit, err := systemd.NewTransientService("transient.service", systemd.ServiceProperties{
		ExecStart: []systemd.ExecCommand{{Path: "/bin/true", Args: []string{"true"}}},
	})
	if err != nil {
		panic(err)
	}
	return unit
}

func (harness *conformanceHarness) Enabled(name systemd.UnitName) bool {
	harness.bus.mu.Lock()
	defer harness.bus.mu.Unlock()
	return harness.bus.enabled[name]
}

func (harness *conformanceHarness) ReloadCalls() uint64 {
	harness.bus.mu.Lock()
	defer harness.bus.mu.Unlock()
	return harness.bus.reloadCalls
}

func (harness *conformanceHarness) PendingJob() systemd.Job {
	harness.bus.mu.Lock()
	harness.bus.holdNextJob = true
	harness.bus.mu.Unlock()
	job, err := harness.manager.Start(context.Background(), harness.ExistingUnit(), systemd.JobModeReplace)
	if err != nil {
		panic(err)
	}
	return job
}

func (harness *conformanceHarness) AwaitWaiter(ctx context.Context, job systemd.Job) error {
	return harness.manager.awaitWaiter(ctx, job.ID)
}

type conformanceBus struct {
	mu           sync.Mutex
	manager      *managerImpl
	signals      chan Signal
	subscription *fakeSubscription
	units        map[systemd.UnitName]systemd.UnitState
	paths        map[ObjectPath]systemd.UnitName
	enabled      map[systemd.UnitName]bool
	reloadCalls  uint64
	nextJob      uint32
	holdNextJob  bool
	closed       bool
}

func newConformanceBus() *conformanceBus {
	return &conformanceBus{
		signals:      make(chan Signal, 64),
		subscription: &fakeSubscription{},
		units: map[systemd.UnitName]systemd.UnitState{
			"demo.service": {
				Name: "demo.service", Load: systemd.LoadStateLoaded,
				Active: systemd.ActiveStateInactive, Sub: "dead",
			},
		},
		paths:   make(map[ObjectPath]systemd.UnitName),
		enabled: make(map[systemd.UnitName]bool),
	}
}

func (bus *conformanceBus) Call(ctx context.Context, call MethodCall) ([]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if bus.closed {
		return nil, errors.New("bus closed")
	}
	switch call.Member {
	case "Subscribe", "Unsubscribe":
		return nil, nil
	case "Reload":
		bus.reloadCalls++
		return nil, nil
	case "EnableUnitFiles":
		name := systemd.UnitName(call.Arguments[0].([]string)[0])
		bus.enabled[name] = true
		return []any{false, []any{}}, nil
	case "DisableUnitFiles":
		name := systemd.UnitName(call.Arguments[0].([]string)[0])
		delete(bus.enabled, name)
		return []any{[]any{}}, nil
	case "StartUnit", "StopUnit", "RestartUnit":
		name := systemd.UnitName(call.Arguments[0].(string))
		if _, exists := bus.units[name]; !exists {
			return nil, conformanceDBusError{name: "org.freedesktop.systemd1.NoSuchUnit"}
		}
		return bus.completeJobLocked(name)
	case "GetUnit":
		name := systemd.UnitName(call.Arguments[0].(string))
		if _, exists := bus.units[name]; !exists {
			return nil, conformanceDBusError{name: "org.freedesktop.systemd1.NoSuchUnit"}
		}
		path := ObjectPath(fmt.Sprintf("/org/freedesktop/systemd1/unit/%d", len(bus.paths)+1))
		bus.paths[path] = name
		return []any{path}, nil
	case "GetAll":
		name, exists := bus.paths[call.Path]
		if !exists {
			return nil, conformanceDBusError{name: "org.freedesktop.systemd1.NoSuchUnit"}
		}
		state := bus.units[name]
		return []any{map[string]any{
			"Id": string(state.Name), "LoadState": string(state.Load),
			"ActiveState": string(state.Active), "SubState": state.Sub,
		}}, nil
	case "StartTransientUnit":
		name := systemd.UnitName(call.Arguments[0].(string))
		if _, exists := bus.units[name]; exists {
			return nil, conformanceDBusError{name: "org.freedesktop.systemd1.UnitExists"}
		}
		bus.units[name] = systemd.UnitState{
			Name: name, Load: systemd.LoadStateLoaded,
			Active: systemd.ActiveStateActive, Sub: "running",
		}
		return bus.completeJobLocked(name)
	default:
		return nil, fmt.Errorf("unexpected method %s", call.Member)
	}
}

func (bus *conformanceBus) Subscribe(SignalMatch) (Subscription, <-chan Signal, error) {
	return bus.subscription, bus.signals, nil
}

func (bus *conformanceBus) Close() error {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	bus.closed = true
	return nil
}

func (bus *conformanceBus) completeJobLocked(name systemd.UnitName) ([]any, error) {
	bus.nextJob++
	jobID := bus.nextJob
	path := ObjectPath(fmt.Sprintf("/org/freedesktop/systemd1/job/%d", jobID))
	if bus.holdNextJob {
		bus.holdNextJob = false
	} else {
		bus.signals <- Signal{
			Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
			Body: []any{jobID, path, string(name), "done"},
		}
	}
	return []any{path}, nil
}

type conformanceDBusError struct {
	name string
}

func (err conformanceDBusError) Error() string {
	return err.name
}

func (err conformanceDBusError) DBusErrorName() string {
	return err.name
}
