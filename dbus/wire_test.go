package dbus

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	godbus "github.com/godbus/dbus/v5"

	systemd "github.com/justusperillieux/systemd"
)

// FR-SYSD-13
func TestGodBusCallsWithWireValuesAndUnwrapsReply(t *testing.T) {
	t.Parallel()

	connection := &fakeGodConnection{
		callReply: &godbus.Call{Body: []any{godbus.ObjectPath("/org/freedesktop/systemd1/job/7")}},
	}
	bus := newGodBus(connection)
	reply, err := bus.Call(context.Background(), MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "StartTransientUnit",
		Arguments: []any{
			"worker.service",
			"fail",
			[]Property{{Name: "Description", Value: "worker"}},
			[]AuxiliaryUnit{},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reply, []any{ObjectPath("/org/freedesktop/systemd1/job/7")}) {
		t.Fatalf("Call() = %#v", reply)
	}
	path, method, arguments := connection.recordedCall()
	if path != managerPath || method != managerInterface+".StartTransientUnit" {
		t.Fatalf("wire call = %q %q", path, method)
	}
	if len(arguments) != 4 {
		t.Fatalf("wire arguments = %#v", arguments)
	}
	if got := godbus.SignatureOf(arguments[2]).String(); got != "a(sv)" {
		t.Fatalf("property signature = %q", got)
	}
	if got := godbus.SignatureOf(arguments[3]).String(); got != "a(sa(sv))" {
		t.Fatalf("auxiliary signature = %q", got)
	}
}

// FR-SYSD-13
func TestGodBusSubscriptionConvertsAndStopsSignals(t *testing.T) {
	t.Parallel()

	connection := &fakeGodConnection{}
	bus := newGodBus(connection)
	subscription, signals, err := bus.Subscribe(SignalMatch{
		Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
	})
	if err != nil {
		t.Fatal(err)
	}
	connection.emit(&godbus.Signal{
		Path: godbus.ObjectPath(managerPath),
		Name: managerInterface + ".JobRemoved",
		Body: []any{uint32(7), godbus.ObjectPath("/org/freedesktop/systemd1/job/7"), "worker.service", "done"},
	})
	select {
	case signal := <-signals:
		want := Signal{
			Path: managerPath, Interface: managerInterface, Member: "JobRemoved",
			Body: []any{uint32(7), ObjectPath("/org/freedesktop/systemd1/job/7"), "worker.service", "done"},
		}
		if !reflect.DeepEqual(signal, want) {
			t.Fatalf("signal = %#v, want %#v", signal, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal was not forwarded")
	}
	if err := subscription.Close(); err != nil {
		t.Fatal(err)
	}
	if err := subscription.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	select {
	case _, open := <-signals:
		if open {
			t.Fatal("signal channel remained open")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal channel was not closed")
	}
	add, remove, unregister := connection.subscriptionCalls()
	if add != 1 || remove != 1 || unregister != 1 {
		t.Fatalf("subscription calls = add %d remove %d unregister %d", add, remove, unregister)
	}
}

// FR-SYSD-13
func TestGodBusPreservesRemoteErrorNames(t *testing.T) {
	t.Parallel()

	remote := godbus.Error{Name: "org.freedesktop.systemd1.NoSuchUnit", Body: []any{"missing"}}
	connection := &fakeGodConnection{callReply: &godbus.Call{Err: remote}}
	bus := newGodBus(connection)
	_, err := bus.Call(context.Background(), MethodCall{
		Path: managerPath, Interface: managerInterface, Member: "GetUnit", Arguments: []any{"missing.service"},
	})
	if !errors.Is(mapTransportError(err), systemd.ErrUnitNotFound) {
		t.Fatalf("Call() error = %v", err)
	}
	var named namedError
	if !errors.As(err, &named) || named.DBusErrorName() != remote.Name {
		t.Fatalf("Call() error = %#v, want named %q", err, remote.Name)
	}
}

// FR-SYSD-11, NFR-SYSD-06
func TestWirePropertiesHaveSystemdDBusSignatures(t *testing.T) {
	t.Parallel()

	properties, err := wireProperties([]Property{
		{Name: "Description", Value: "worker"},
		{Name: "ExecStart", Value: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}},
		{Name: "ExtraFileDescriptors", Value: []NamedFileDescriptor{{Name: "http", Descriptor: 7}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := godbus.SignatureOf(properties).String(); got != "a(sv)" {
		t.Fatalf("property signature = %q, want %q", got, "a(sv)")
	}
	if got := properties[1].Value.Signature().String(); got != "a(sasb)" {
		t.Fatalf("ExecStart signature = %q, want %q", got, "a(sasb)")
	}
	if got := properties[2].Value.Signature().String(); got != "a(hs)" {
		t.Fatalf("ExtraFileDescriptors signature = %q, want %q", got, "a(hs)")
	}
	descriptors, ok := properties[2].Value.Value().([]wireNamedFileDescriptor)
	if !ok || len(descriptors) != 1 || descriptors[0].Descriptor != 7 || descriptors[0].Name != "http" {
		t.Fatalf("ExtraFileDescriptors value = %#v", properties[2].Value.Value())
	}

	auxiliaries, err := wireAuxiliaryUnits([]AuxiliaryUnit{{Name: "helper.service", Properties: []Property{{Name: "Description", Value: "helper"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := godbus.SignatureOf(auxiliaries).String(); got != "a(sa(sv))" {
		t.Fatalf("auxiliary signature = %q, want %q", got, "a(sa(sv))")
	}
}

// FR-SYSD-13
func TestWireConversionUnwrapsPathsAndVariants(t *testing.T) {
	t.Parallel()

	got, err := unwrapValues([]any{
		godbus.ObjectPath("/org/freedesktop/systemd1/job/7"),
		map[string]godbus.Variant{
			"Id":          godbus.MakeVariant("demo.service"),
			"LoadState":   godbus.MakeVariant("loaded"),
			"ActiveState": godbus.MakeVariant("active"),
			"SubState":    godbus.MakeVariant("running"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{
		ObjectPath("/org/freedesktop/systemd1/job/7"),
		map[string]any{
			"Id":          "demo.service",
			"LoadState":   "loaded",
			"ActiveState": "active",
			"SubState":    "running",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unwrapValues() = %#v, want %#v", got, want)
	}
}

// FR-SYSD-13
func TestGodBusErrorPreservesNameAndCause(t *testing.T) {
	t.Parallel()

	cause := errors.New("unit does not exist")
	err := newNamedDBusError("org.freedesktop.systemd1.NoSuchUnit", cause)
	if err.DBusErrorName() != "org.freedesktop.systemd1.NoSuchUnit" {
		t.Fatalf("DBusErrorName() = %q", err.DBusErrorName())
	}
	if !errors.Is(err, cause) {
		t.Fatalf("error %v does not preserve %v", err, cause)
	}
	if mapped := mapTransportError(err); !errors.Is(mapped, systemd.ErrUnitNotFound) || !errors.Is(mapped, cause) {
		t.Fatalf("mapTransportError() = %v", mapped)
	}
}

// FR-SYSD-10
func TestUnknownObjectMapsToUnitNotFound(t *testing.T) {
	t.Parallel()

	cause := errors.New("object vanished")
	err := newNamedDBusError("org.freedesktop.DBus.Error.UnknownObject", cause)
	if mapped := mapTransportError(err); !errors.Is(mapped, systemd.ErrUnitNotFound) || !errors.Is(mapped, cause) {
		t.Fatalf("mapTransportError() = %v", mapped)
	}
}

type fakeGodConnection struct {
	mu              sync.Mutex
	callReply       *godbus.Call
	callPath        ObjectPath
	callMethod      string
	callArguments   []any
	signalChannel   chan<- *godbus.Signal
	addMatchCalls   int
	removeCalls     int
	unregisterCalls int
	closed          int
}

func (connection *fakeGodConnection) call(
	_ context.Context,
	path ObjectPath,
	method string,
	arguments ...any,
) *godbus.Call {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	connection.callPath = path
	connection.callMethod = method
	connection.callArguments = append([]any(nil), arguments...)
	if connection.callReply == nil {
		return &godbus.Call{}
	}
	return connection.callReply
}

func (connection *fakeGodConnection) addMatchSignal(...godbus.MatchOption) error {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	connection.addMatchCalls++
	return nil
}

func (connection *fakeGodConnection) removeMatchSignal(...godbus.MatchOption) error {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	connection.removeCalls++
	return nil
}

func (connection *fakeGodConnection) signal(channel chan<- *godbus.Signal) {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	connection.signalChannel = channel
}

func (connection *fakeGodConnection) removeSignal(chan<- *godbus.Signal) {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	connection.unregisterCalls++
}

func (connection *fakeGodConnection) close() error {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	connection.closed++
	return nil
}

func (connection *fakeGodConnection) emit(signal *godbus.Signal) {
	connection.mu.Lock()
	channel := connection.signalChannel
	connection.mu.Unlock()
	channel <- signal
}

func (connection *fakeGodConnection) recordedCall() (ObjectPath, string, []any) {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	return connection.callPath, connection.callMethod, append([]any(nil), connection.callArguments...)
}

func (connection *fakeGodConnection) subscriptionCalls() (int, int, int) {
	connection.mu.Lock()
	defer connection.mu.Unlock()
	return connection.addMatchCalls, connection.removeCalls, connection.unregisterCalls
}
