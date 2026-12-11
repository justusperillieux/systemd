package dbus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"

	systemd "github.com/justusperillieux/systemd"
)

var _ systemd.Manager = (*managerImpl)(nil)

type managerImpl struct {
	bus          Bus
	subscription Subscription
	signals      <-chan Signal

	mu            sync.Mutex
	closed        bool
	jobs          map[uint32]systemd.UnitName
	results       map[uint32]systemd.JobResult
	notifications map[uint32]chan struct{}
	waiters       map[uint32]int
	waiterEvents  chan struct{}
	closedCh      chan struct{}
	stopSignals   chan struct{}
	signalDone    chan struct{}

	closeOnce sync.Once
	closeErr  error
}

// NewWithBus constructs a manager around an injected transport. The manager
// takes ownership of bus whether construction succeeds or fails.
func NewWithBus(bus Bus) (systemd.Manager, error) {
	if nilInterface(bus) {
		return nil, ErrInvalidBus
	}
	subscription, signals, err := bus.Subscribe(SignalMatch{
		Path:      managerPath,
		Interface: managerInterface,
		Member:    "JobRemoved",
	})
	if err != nil {
		return nil, errors.Join(err, bus.Close())
	}
	if nilInterface(subscription) || signals == nil {
		closeErr := bus.Close()
		if !nilInterface(subscription) {
			closeErr = errors.Join(subscription.Close(), closeErr)
		}
		return nil, errors.Join(ErrMalformedReply, closeErr)
	}
	reply, subscribeErr := bus.Call(context.Background(), MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "Subscribe",
	})
	if subscribeErr != nil || len(reply) != 0 {
		if subscribeErr == nil {
			subscribeErr = ErrMalformedReply
		}
		return nil, errors.Join(mapTransportError(subscribeErr), subscription.Close(), bus.Close())
	}
	manager := &managerImpl{
		bus:           bus,
		subscription:  subscription,
		signals:       signals,
		jobs:          make(map[uint32]systemd.UnitName),
		results:       make(map[uint32]systemd.JobResult),
		notifications: make(map[uint32]chan struct{}),
		waiters:       make(map[uint32]int),
		waiterEvents:  make(chan struct{}, 1),
		closedCh:      make(chan struct{}),
		stopSignals:   make(chan struct{}),
		signalDone:    make(chan struct{}),
	}
	go manager.dispatchSignals()
	return manager, nil
}

func (manager *managerImpl) Close() error {
	manager.closeOnce.Do(func() {
		manager.markClosed()

		close(manager.stopSignals)
		_, unsubscribeErr := manager.bus.Call(context.Background(), MethodCall{
			Path: managerPath, Interface: managerInterface, Member: "Unsubscribe",
		})
		subscriptionErr := manager.subscription.Close()
		busErr := manager.bus.Close()
		<-manager.signalDone
		manager.closeErr = errors.Join(unsubscribeErr, subscriptionErr, busErr)
	})
	return manager.closeErr
}

func (manager *managerImpl) markClosed() {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed {
		return
	}
	manager.closed = true
	manager.results = nil
	close(manager.closedCh)
}

func (manager *managerImpl) Reload(ctx context.Context) error {
	return manager.call(ctx, nil, MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "Reload",
	}, nil)
}

func (manager *managerImpl) Enable(ctx context.Context, name systemd.UnitName) error {
	return manager.call(ctx, func() error { return name.ValidateConcrete() }, MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "EnableUnitFiles",
		Arguments: []any{[]string{string(name)}, false, false},
	}, nil)
}

func (manager *managerImpl) Disable(ctx context.Context, name systemd.UnitName) error {
	return manager.call(ctx, func() error { return name.ValidateConcrete() }, MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "DisableUnitFiles",
		Arguments: []any{[]string{string(name)}, false},
	}, nil)
}

func (manager *managerImpl) Start(ctx context.Context, name systemd.UnitName, mode systemd.JobMode) (systemd.Job, error) {
	return manager.startJob(ctx, "StartUnit", name, mode)
}

func (manager *managerImpl) Stop(ctx context.Context, name systemd.UnitName, mode systemd.JobMode) (systemd.Job, error) {
	return manager.startJob(ctx, "StopUnit", name, mode)
}

func (manager *managerImpl) Restart(ctx context.Context, name systemd.UnitName, mode systemd.JobMode) (systemd.Job, error) {
	return manager.startJob(ctx, "RestartUnit", name, mode)
}

func (manager *managerImpl) State(ctx context.Context, name systemd.UnitName) (systemd.UnitState, error) {
	if err := ctx.Err(); err != nil {
		return systemd.UnitState{}, err
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return systemd.UnitState{}, err
	}
	if manager.closed {
		return systemd.UnitState{}, systemd.ErrManagerClosed
	}
	if err := name.ValidateConcrete(); err != nil {
		return systemd.UnitState{}, err
	}
	reply, err := manager.bus.Call(ctx, MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "GetUnit",
		Arguments: []any{string(name)},
	})
	if err != nil {
		return systemd.UnitState{}, mapTransportError(err)
	}
	path, err := replyObjectPath(reply)
	if err != nil {
		return systemd.UnitState{}, err
	}
	reply, err = manager.bus.Call(ctx, MethodCall{
		Path: path, Interface: propertiesInterface, Member: "GetAll",
		Arguments: []any{unitInterface},
	})
	if err != nil {
		return systemd.UnitState{}, mapTransportError(err)
	}
	properties, err := replyProperties(reply)
	if err != nil {
		return systemd.UnitState{}, err
	}
	state := systemd.UnitState{
		Name:   systemd.UnitName(propertyString(properties, "Id")),
		Load:   systemd.LoadState(propertyString(properties, "LoadState")),
		Active: systemd.ActiveState(propertyString(properties, "ActiveState")),
		Sub:    propertyString(properties, "SubState"),
	}
	if err := state.Validate(); err != nil {
		return systemd.UnitState{}, errors.Join(ErrMalformedReply, err)
	}
	return state, nil
}

func (manager *managerImpl) StartTransient(ctx context.Context, unit systemd.TransientUnit) (systemd.Job, error) {
	if err := ctx.Err(); err != nil {
		return systemd.Job{}, err
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return systemd.Job{}, err
	}
	if manager.closed {
		return systemd.Job{}, systemd.ErrManagerClosed
	}
	if err := unit.Validate(); err != nil {
		return systemd.Job{}, err
	}
	properties, cleanup, err := encodeTransient(unit)
	if err != nil {
		return systemd.Job{}, err
	}
	reply, callErr := manager.bus.Call(ctx, MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "StartTransientUnit",
		Arguments: []any{string(unit.Name), "fail", properties, []AuxiliaryUnit{}},
	})
	cleanupErr := cleanup()
	if callErr != nil {
		return systemd.Job{}, errors.Join(mapTransportError(callErr), cleanupErr)
	}
	path, err := replyObjectPath(reply)
	if err != nil {
		return systemd.Job{}, errors.Join(err, cleanupErr)
	}
	jobID, err := jobIDFromPath(path)
	if err != nil {
		return systemd.Job{}, errors.Join(err, cleanupErr)
	}
	job := systemd.Job{ID: jobID, Unit: unit.Name}
	if err := manager.registerJob(job); err != nil {
		return systemd.Job{}, errors.Join(err, cleanupErr)
	}
	return job, cleanupErr
}

func (manager *managerImpl) Wait(ctx context.Context, job systemd.Job) (systemd.JobResult, error) {
	if err := ctx.Err(); err != nil {
		return systemd.JobResult{}, err
	}
	for {
		manager.mu.Lock()
		if err := ctx.Err(); err != nil {
			manager.mu.Unlock()
			return systemd.JobResult{}, err
		}
		if manager.closed {
			manager.mu.Unlock()
			return systemd.JobResult{}, systemd.ErrManagerClosed
		}
		if err := job.Validate(); err != nil {
			manager.mu.Unlock()
			return systemd.JobResult{}, err
		}
		knownUnit, known := manager.jobs[job.ID]
		if !known || knownUnit != job.Unit {
			manager.mu.Unlock()
			return systemd.JobResult{}, fmt.Errorf("%w: job was not created by this manager", systemd.ErrInvalidJob)
		}
		if result, complete := manager.results[job.ID]; complete {
			manager.mu.Unlock()
			return result, nil
		}
		notification := manager.notifications[job.ID]
		if notification == nil {
			notification = make(chan struct{})
			manager.notifications[job.ID] = notification
		}
		manager.waiters[job.ID]++
		select {
		case manager.waiterEvents <- struct{}{}:
		default:
		}
		manager.mu.Unlock()

		select {
		case <-ctx.Done():
			manager.removeWaiter(job.ID)
			return systemd.JobResult{}, ctx.Err()
		case <-manager.closedCh:
			manager.removeWaiter(job.ID)
			return systemd.JobResult{}, systemd.ErrManagerClosed
		case <-notification:
			manager.removeWaiter(job.ID)
		}
	}
}

func (manager *managerImpl) call(ctx context.Context, validate func() error, call MethodCall, handle func([]any) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if manager.closed {
		return systemd.ErrManagerClosed
	}
	if validate != nil {
		if err := validate(); err != nil {
			return err
		}
	}
	reply, err := manager.bus.Call(ctx, call)
	if err != nil {
		return mapTransportError(err)
	}
	if handle != nil {
		return handle(reply)
	}
	return nil
}

func (manager *managerImpl) startJob(ctx context.Context, member string, name systemd.UnitName, mode systemd.JobMode) (systemd.Job, error) {
	var job systemd.Job
	err := manager.call(ctx, func() error {
		if err := name.ValidateConcrete(); err != nil {
			return err
		}
		return mode.Validate()
	}, MethodCall{
		Path: managerPath, Interface: managerInterface, Member: member,
		Arguments: []any{string(name), string(mode)},
	}, func(reply []any) error {
		path, err := replyObjectPath(reply)
		if err != nil {
			return err
		}
		jobID, err := jobIDFromPath(path)
		if err != nil {
			return err
		}
		job = systemd.Job{ID: jobID, Unit: name}
		if err := job.Validate(); err != nil {
			return errors.Join(ErrMalformedReply, err)
		}
		return manager.registerJob(job)
	})
	return job, err
}

func (manager *managerImpl) registerJob(job systemd.Job) error {
	if err := job.Validate(); err != nil {
		return errors.Join(ErrMalformedReply, err)
	}
	if _, exists := manager.jobs[job.ID]; exists {
		return fmt.Errorf("%w: duplicate job ID %d", ErrMalformedReply, job.ID)
	}
	manager.jobs[job.ID] = job.Unit
	return nil
}

func (manager *managerImpl) dispatchSignals() {
	defer close(manager.signalDone)
	for {
		select {
		case <-manager.stopSignals:
			return
		case signal, open := <-manager.signals:
			if !open {
				manager.markClosed()
				return
			}
			manager.handleSignal(signal)
		}
	}
}

func (manager *managerImpl) handleSignal(signal Signal) {
	if signal.Path != managerPath || signal.Interface != managerInterface || signal.Member != "JobRemoved" || len(signal.Body) != 4 {
		return
	}
	jobID, ok := signal.Body[0].(uint32)
	if !ok {
		return
	}
	jobPath, ok := signal.Body[1].(ObjectPath)
	if !ok {
		return
	}
	pathJobID, err := jobIDFromPath(jobPath)
	if err != nil || pathJobID != jobID {
		return
	}
	unit, ok := signal.Body[2].(string)
	if !ok {
		return
	}
	outcome, ok := signal.Body[3].(string)
	if !ok {
		return
	}
	result := systemd.JobResult{
		Job:     systemd.Job{ID: jobID, Unit: systemd.UnitName(unit)},
		Outcome: systemd.JobOutcome(outcome),
	}
	if err := result.Validate(); err != nil {
		return
	}

	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.jobs[jobID] != result.Job.Unit {
		return
	}
	if _, exists := manager.results[jobID]; exists {
		return
	}
	manager.results[jobID] = result
	if notification := manager.notifications[jobID]; notification != nil {
		close(notification)
		delete(manager.notifications, jobID)
	}
}

func (manager *managerImpl) removeWaiter(jobID uint32) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.waiters[jobID]--
	if manager.waiters[jobID] == 0 {
		delete(manager.waiters, jobID)
	}
}

func (manager *managerImpl) awaitWaiter(ctx context.Context, jobID uint32) error {
	for {
		manager.mu.Lock()
		registered := manager.waiters[jobID] > 0
		manager.mu.Unlock()
		if registered {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-manager.waiterEvents:
		}
	}
}

func replyObjectPath(reply []any) (ObjectPath, error) {
	if len(reply) != 1 {
		return "", ErrMalformedReply
	}
	path, ok := reply[0].(ObjectPath)
	if !ok || path == "" {
		return "", ErrMalformedReply
	}
	return path, nil
}

func replyProperties(reply []any) (map[string]any, error) {
	if len(reply) != 1 {
		return nil, ErrMalformedReply
	}
	properties, ok := reply[0].(map[string]any)
	if !ok {
		return nil, ErrMalformedReply
	}
	return properties, nil
}

func propertyString(properties map[string]any, name string) string {
	value, _ := properties[name].(string)
	return value
}

func jobIDFromPath(path ObjectPath) (uint32, error) {
	const prefix = "/org/freedesktop/systemd1/job/"
	value := string(path)
	if !strings.HasPrefix(value, prefix) {
		return 0, ErrMalformedReply
	}
	parsed, err := strconv.ParseUint(strings.TrimPrefix(value, prefix), 10, 32)
	if err != nil || parsed == 0 {
		return 0, ErrMalformedReply
	}
	return uint32(parsed), nil
}

func mapTransportError(err error) error {
	if err == nil {
		return nil
	}
	if named, ok := err.(namedError); ok {
		switch named.DBusErrorName() {
		case "org.freedesktop.systemd1.NoSuchUnit", "org.freedesktop.systemd1.LoadFailed", "org.freedesktop.DBus.Error.UnknownObject":
			return errors.Join(systemd.ErrUnitNotFound, err)
		case "org.freedesktop.systemd1.UnitExists", "org.freedesktop.systemd1.UnitAlreadyExists":
			return errors.Join(systemd.ErrUnitExists, err)
		}
	}
	return err
}

func nilInterface(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}
