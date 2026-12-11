package dbus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"

	systemd "github.com/justusperillieux/systemd"
)

// FR-SYSD-09, NFR-SYSD-06
func TestNewSubscribesToJobCompletionAndOwnsConnection(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	manager, err := NewWithBus(bus)
	if err != nil {
		t.Fatal(err)
	}
	wantMatch := SignalMatch{
		Path:      managerPath,
		Interface: managerInterface,
		Member:    "JobRemoved",
	}
	if got := bus.matches(); !reflect.DeepEqual(got, []SignalMatch{wantMatch}) {
		t.Fatalf("signal matches = %#v, want %#v", got, []SignalMatch{wantMatch})
	}
	if got := bus.calls(); !reflect.DeepEqual(got, []MethodCall{{
		Path: managerPath, Interface: managerInterface, Member: "Subscribe",
	}}) {
		t.Fatalf("constructor calls = %#v", got)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	if got := bus.subscription.closeCalls(); got != 1 {
		t.Fatalf("subscription close calls = %d, want 1", got)
	}
	if got := bus.closeCalls(); got != 1 {
		t.Fatalf("bus close calls = %d, want 1", got)
	}
	wantCalls := []MethodCall{
		{Path: managerPath, Interface: managerInterface, Member: "Subscribe"},
		{Path: managerPath, Interface: managerInterface, Member: "Unsubscribe"},
	}
	if got := bus.calls(); !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("lifecycle calls = %#v, want %#v", got, wantCalls)
	}
}

// FR-SYSD-09, NFR-SYSD-06
func TestNewUsesConnector(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("system bus connector is Linux-only")
	}

	bus := newFakeBus()
	connectCalls := 0
	manager, err := New(func() (Bus, error) {
		connectCalls++
		return bus, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("manager.Close() = %v", err)
		}
	})
	if connectCalls != 1 {
		t.Fatalf("connector calls = %d, want 1", connectCalls)
	}
}

// FR-SYSD-09, NFR-SYSD-06
func TestNewClosesConnectionWhenSubscriptionFails(t *testing.T) {
	t.Parallel()

	want := errors.New("subscribe failed")
	bus := newFakeBus()
	bus.subscribeErr = want
	if _, err := NewWithBus(bus); !errors.Is(err, want) {
		t.Fatalf("NewWithBus() = %v, want %v", err, want)
	}
	if got := bus.closeCalls(); got != 1 {
		t.Fatalf("bus close calls = %d, want 1", got)
	}
}

// FR-SYSD-10
func TestManagerMapsPortableOperationsToSystemdMethods(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	bus.call = func(_ context.Context, call MethodCall) ([]any, error) {
		switch call.Member {
		case "StartUnit":
			return []any{ObjectPath("/org/freedesktop/systemd1/job/41")}, nil
		case "StopUnit":
			return []any{ObjectPath("/org/freedesktop/systemd1/job/42")}, nil
		case "RestartUnit":
			return []any{ObjectPath("/org/freedesktop/systemd1/job/43")}, nil
		default:
			return nil, nil
		}
	}
	manager := newManagerForTest(t, bus)
	ctx := context.Background()
	name := systemd.UnitName("demo.service")

	if err := manager.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enable(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := manager.Disable(ctx, name); err != nil {
		t.Fatal(err)
	}
	start, err := manager.Start(ctx, name, systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := manager.Stop(ctx, name, systemd.JobModeFail)
	if err != nil {
		t.Fatal(err)
	}
	restart, err := manager.Restart(ctx, name, systemd.JobModeIgnoreDependencies)
	if err != nil {
		t.Fatal(err)
	}
	if start.ID != 41 || stop.ID != 42 || restart.ID != 43 {
		t.Fatalf("jobs = %#v %#v %#v", start, stop, restart)
	}

	want := []MethodCall{
		{Path: managerPath, Interface: managerInterface, Member: "Subscribe"},
		{Path: managerPath, Interface: managerInterface, Member: "Reload"},
		{Path: managerPath, Interface: managerInterface, Member: "EnableUnitFiles", Arguments: []any{[]string{"demo.service"}, false, false}},
		{Path: managerPath, Interface: managerInterface, Member: "DisableUnitFiles", Arguments: []any{[]string{"demo.service"}, false}},
		{Path: managerPath, Interface: managerInterface, Member: "StartUnit", Arguments: []any{"demo.service", "replace"}},
		{Path: managerPath, Interface: managerInterface, Member: "StopUnit", Arguments: []any{"demo.service", "fail"}},
		{Path: managerPath, Interface: managerInterface, Member: "RestartUnit", Arguments: []any{"demo.service", "ignore-dependencies"}},
	}
	if got := bus.calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %#v, want %#v", got, want)
	}
}

// FR-SYSD-10
func TestManagerStateReadsUnitProperties(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	bus.call = func(_ context.Context, call MethodCall) ([]any, error) {
		switch call.Member {
		case "GetUnit":
			return []any{ObjectPath("/org/freedesktop/systemd1/unit/demo_2eservice")}, nil
		case "GetAll":
			return []any{map[string]any{
				"Id":          "demo.service",
				"LoadState":   "loaded",
				"ActiveState": "active",
				"SubState":    "running",
			}}, nil
		default:
			return nil, errors.New("unexpected method")
		}
	}
	manager := newManagerForTest(t, bus)
	state, err := manager.State(context.Background(), "demo.service")
	if err != nil {
		t.Fatal(err)
	}
	want := systemd.UnitState{
		Name:   "demo.service",
		Load:   systemd.LoadStateLoaded,
		Active: systemd.ActiveStateActive,
		Sub:    "running",
	}
	if state != want {
		t.Fatalf("State() = %#v, want %#v", state, want)
	}
	wantCalls := []MethodCall{
		{Path: managerPath, Interface: managerInterface, Member: "Subscribe"},
		{Path: managerPath, Interface: managerInterface, Member: "GetUnit", Arguments: []any{"demo.service"}},
		{Path: "/org/freedesktop/systemd1/unit/demo_2eservice", Interface: propertiesInterface, Member: "GetAll", Arguments: []any{unitInterface}},
	}
	if got := bus.calls(); !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("calls = %#v, want %#v", got, wantCalls)
	}
}

// FR-SYSD-12
func TestWaitMatchesOnlyTheRequestedJobAndRetainsResults(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	var next uint32
	bus.call = func(_ context.Context, call MethodCall) ([]any, error) {
		if call.Member != "StartUnit" {
			return nil, errors.New("unexpected method")
		}
		next++
		return []any{ObjectPath("/org/freedesktop/systemd1/job/" + string(rune('0'+next)))}, nil
	}
	manager := newManagerForTest(t, bus)
	first, err := manager.Start(context.Background(), "first.service", systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Start(context.Background(), "second.service", systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}

	bus.emit(Signal{
		Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
		Body: []any{second.ID, ObjectPath("/org/freedesktop/systemd1/job/2"), "second.service", "done"},
	})
	secondResult := waitWithDeadline(t, manager, second)
	if secondResult.Job != second || secondResult.Outcome != systemd.JobOutcomeDone {
		t.Fatalf("Wait(second) = %#v", secondResult)
	}

	firstResult := make(chan systemd.JobResult, 1)
	firstError := make(chan error, 1)
	go func() {
		result, waitErr := manager.Wait(context.Background(), first)
		firstResult <- result
		firstError <- waitErr
	}()
	concrete := manager.(*managerImpl)
	awaitWaiter(t, concrete, first.ID)
	select {
	case result := <-firstResult:
		t.Fatalf("first waiter completed from second signal: %#v", result)
	default:
	}

	bus.emit(Signal{
		Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
		Body: []any{first.ID, ObjectPath("/org/freedesktop/systemd1/job/1"), "first.service", "failed"},
	})
	select {
	case err := <-firstError:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first waiter remained blocked")
	}
	result := <-firstResult
	if result.Job != first || result.Outcome != systemd.JobOutcomeFailed {
		t.Fatalf("Wait(first) = %#v", result)
	}
	late := waitWithDeadline(t, manager, first)
	if late != result {
		t.Fatalf("late Wait() = %#v, want %#v", late, result)
	}
}

// FR-SYSD-12
func TestWaitRejectsJobRemovedWithMismatchedObjectPath(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	var next uint32
	bus.call = func(_ context.Context, call MethodCall) ([]any, error) {
		if call.Member != "StartUnit" {
			return nil, errors.New("unexpected method")
		}
		next++
		return []any{ObjectPath(fmt.Sprintf("/org/freedesktop/systemd1/job/%d", next))}, nil
	}
	portable := newManagerForTest(t, bus)
	first, err := portable.Start(context.Background(), "first.service", systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}
	second, err := portable.Start(context.Background(), "second.service", systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}
	bus.emit(Signal{
		Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
		Body: []any{first.ID, ObjectPath("/org/freedesktop/systemd1/job/2"), "first.service", "done"},
	})
	bus.emit(Signal{
		Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
		Body: []any{second.ID, ObjectPath("/org/freedesktop/systemd1/job/2"), "second.service", "done"},
	})
	waitWithDeadline(t, portable, second)
	manager := portable.(*managerImpl)
	manager.mu.Lock()
	_, completed := manager.results[first.ID]
	manager.mu.Unlock()
	if completed {
		t.Fatal("mismatched object path completed the first job")
	}
	bus.emit(Signal{
		Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
		Body: []any{first.ID, ObjectPath("/org/freedesktop/systemd1/job/1"), "first.service", "done"},
	})
	waitWithDeadline(t, portable, first)
}

// FR-SYSD-08, NFR-SYSD-01
func TestCanceledContextPrecedesValidationClosedStateAndTransport(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	manager := newManagerForTest(t, bus)
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	baselineCalls := len(bus.calls())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.Start(ctx, "invalid", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start() = %v, want %v", err, context.Canceled)
	}
	if got := bus.calls(); len(got) != baselineCalls {
		t.Fatalf("canceled operation made calls: %#v", got)
	}
}

// FR-SYSD-08, NFR-SYSD-01
func TestCloseUnblocksPendingWaiter(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	bus.call = func(_ context.Context, _ MethodCall) ([]any, error) {
		return []any{ObjectPath("/org/freedesktop/systemd1/job/9")}, nil
	}
	manager := newManagerForTest(t, bus)
	job, err := manager.Start(context.Background(), "demo.service", systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}
	waitErr := make(chan error, 1)
	go func() {
		_, err := manager.Wait(context.Background(), job)
		waitErr <- err
	}()
	awaitWaiter(t, manager.(*managerImpl), job.ID)
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waitErr:
		if !errors.Is(err, systemd.ErrManagerClosed) {
			t.Fatalf("Wait() = %v, want %v", err, systemd.ErrManagerClosed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close stranded waiter")
	}
}

// FR-SYSD-12
func TestSignalStreamClosureMakesManagerTerminal(t *testing.T) {
	t.Parallel()

	bus := newFakeBus()
	bus.call = func(_ context.Context, call MethodCall) ([]any, error) {
		if call.Member != "StartUnit" {
			return nil, errors.New("unexpected method")
		}
		return []any{ObjectPath("/org/freedesktop/systemd1/job/10")}, nil
	}
	manager := newManagerForTest(t, bus)
	job, err := manager.Start(context.Background(), "demo.service", systemd.JobModeReplace)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	waitErr := make(chan error, 1)
	go func() {
		_, err := manager.Wait(ctx, job)
		waitErr <- err
	}()
	awaitWaiter(t, manager.(*managerImpl), job.ID)
	close(bus.signals)

	if err := <-waitErr; !errors.Is(err, systemd.ErrManagerClosed) {
		t.Fatalf("Wait() = %v, want %v", err, systemd.ErrManagerClosed)
	}
	if err := manager.Reload(context.Background()); !errors.Is(err, systemd.ErrManagerClosed) {
		t.Fatalf("Reload() = %v, want %v", err, systemd.ErrManagerClosed)
	}
}

func newManagerForTest(t *testing.T, bus *fakeBus) systemd.Manager {
	t.Helper()
	manager, err := NewWithBus(bus)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("Close() = %v", err)
		}
	})
	return manager
}

func waitWithDeadline(t *testing.T, manager systemd.Manager, job systemd.Job) systemd.JobResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := manager.Wait(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func awaitWaiter(t *testing.T, manager *managerImpl, jobID uint32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := manager.awaitWaiter(ctx, jobID); err != nil {
		t.Fatal(err)
	}
}

type fakeBus struct {
	mu            sync.Mutex
	call          func(context.Context, MethodCall) ([]any, error)
	recordedCalls []MethodCall
	recordedMatch []SignalMatch
	signals       chan Signal
	subscription  *fakeSubscription
	subscribeErr  error
	closed        int
}

func newFakeBus() *fakeBus {
	return &fakeBus{
		signals:      make(chan Signal, 16),
		subscription: &fakeSubscription{},
	}
}

func (bus *fakeBus) Call(ctx context.Context, call MethodCall) ([]any, error) {
	bus.mu.Lock()
	bus.recordedCalls = append(bus.recordedCalls, cloneMethodCall(call))
	callback := bus.call
	bus.mu.Unlock()
	if call.Member == "Subscribe" || call.Member == "Unsubscribe" {
		return nil, nil
	}
	if callback == nil {
		return nil, nil
	}
	return callback(ctx, call)
}

func (bus *fakeBus) Subscribe(match SignalMatch) (Subscription, <-chan Signal, error) {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	bus.recordedMatch = append(bus.recordedMatch, match)
	if bus.subscribeErr != nil {
		return nil, nil, bus.subscribeErr
	}
	return bus.subscription, bus.signals, nil
}

func (bus *fakeBus) Close() error {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	bus.closed++
	return nil
}

func (bus *fakeBus) calls() []MethodCall {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	return append([]MethodCall(nil), bus.recordedCalls...)
}

func (bus *fakeBus) matches() []SignalMatch {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	return append([]SignalMatch(nil), bus.recordedMatch...)
}

func (bus *fakeBus) closeCalls() int {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	return bus.closed
}

func (bus *fakeBus) emit(signal Signal) {
	bus.signals <- signal
}

type fakeSubscription struct {
	mu     sync.Mutex
	closed int
}

func (subscription *fakeSubscription) Close() error {
	subscription.mu.Lock()
	defer subscription.mu.Unlock()
	subscription.closed++
	return nil
}

func (subscription *fakeSubscription) closeCalls() int {
	subscription.mu.Lock()
	defer subscription.mu.Unlock()
	return subscription.closed
}

func cloneMethodCall(call MethodCall) MethodCall {
	clone := call
	clone.Arguments = append([]any(nil), call.Arguments...)
	return clone
}
