//go:build linux || darwin

package dbus

import (
	"context"
	"errors"
	"reflect"
	"syscall"
	"testing"
	"time"

	systemd "github.com/justusperillieux/systemd"
)

// FR-SYSD-11, NFR-SYSD-06
func TestStartTransientSendsFailModeAndCleansBusOwnedDescriptors(t *testing.T) {
	read, write, err := pipeDescriptors()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Close(read); err != nil {
			t.Errorf("close read end = %v", err)
		}
	})
	t.Cleanup(func() {
		if err := syscall.Close(write); err != nil {
			t.Errorf("close write end = %v", err)
		}
	})
	unit, err := systemd.NewTransientService("worker.service", systemd.ServiceProperties{
		ExecStart:       []systemd.ExecCommand{{Path: "/bin/true", Args: []string{"true"}}},
		FileDescriptors: []systemd.FileDescriptor{{Name: "ready", Number: read}},
	})
	if err != nil {
		t.Fatal(err)
	}

	var duplicate int
	bus := newFakeBus()
	bus.call = func(_ context.Context, call MethodCall) ([]any, error) {
		if call.Member != "StartTransientUnit" {
			return nil, errors.New("unexpected method")
		}
		if len(call.Arguments) != 4 || call.Arguments[0] != "worker.service" || call.Arguments[1] != "fail" {
			t.Fatalf("StartTransientUnit arguments = %#v", call.Arguments)
		}
		properties, ok := call.Arguments[2].([]Property)
		if !ok {
			t.Fatalf("properties = %T", call.Arguments[2])
		}
		if auxiliaries, ok := call.Arguments[3].([]AuxiliaryUnit); !ok || len(auxiliaries) != 0 {
			t.Fatalf("auxiliary units = %#v", call.Arguments[3])
		}
		for _, property := range properties {
			if property.Name == "ExtraFileDescriptors" {
				descriptors := property.Value.([]NamedFileDescriptor)
				duplicate = int(descriptors[0].Descriptor)
			}
		}
		if duplicate == 0 || duplicate == read {
			t.Fatalf("bus descriptor = %d, original %d", duplicate, read)
		}
		if err := descriptorOpen(duplicate); err != nil {
			t.Fatalf("bus descriptor was closed during call: %v", err)
		}
		return []any{ObjectPath("/org/freedesktop/systemd1/job/7")}, nil
	}
	manager := newManagerForTest(t, bus)
	job, err := manager.StartTransient(context.Background(), unit)
	if err != nil {
		t.Fatal(err)
	}
	if job != (systemd.Job{ID: 7, Unit: "worker.service"}) {
		t.Fatalf("StartTransient() = %#v", job)
	}
	if err := descriptorOpen(duplicate); err == nil {
		t.Fatal("bus-owned descriptor remained open after StartTransient returned")
	}
	if err := descriptorOpen(read); err != nil {
		t.Fatalf("caller descriptor was closed: %v", err)
	}
}

// FR-SYSD-11, NFR-SYSD-06
func TestEncodeTransientServiceUsesExactSystemdPropertyShapes(t *testing.T) {
	t.Parallel()

	read, write, err := pipeDescriptors()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Close(read); err != nil {
			t.Errorf("close read end = %v", err)
		}
	})
	t.Cleanup(func() {
		if err := syscall.Close(write); err != nil {
			t.Errorf("close write end = %v", err)
		}
	})

	memory := uint64(0)
	cpu := 1500 * time.Microsecond
	startTimeout := time.Duration(0)
	stopTimeout := 3 * time.Second
	storeMax := uint32(0)
	properties := systemd.ServiceProperties{
		UnitProperties: systemd.UnitProperties{
			Description:       "worker",
			Slice:             "workload.slice",
			MemoryMaxBytes:    &memory,
			CPUQuotaPerSecond: &cpu,
			After:             []systemd.UnitName{"network.target"},
			Wants:             []systemd.UnitName{"metrics.service"},
			Requires:          []systemd.UnitName{"database.service"},
		},
		ExecStart: []systemd.ExecCommand{{
			Path: "/usr/bin/worker", Args: []string{"worker", "--serve"}, IgnoreFailure: true,
		}},
		Environment:            map[string]string{"Z_LAST": "z", "A_FIRST": "a"},
		WorkingDirectory:       "/srv/worker",
		User:                   "worker",
		Group:                  "worker",
		Restart:                systemd.RestartOnFailure,
		TimeoutStart:           &startTimeout,
		TimeoutStop:            &stopTimeout,
		FileDescriptorStoreMax: &storeMax,
		FileDescriptors:        []systemd.FileDescriptor{{Name: "http", Number: read}},
	}
	unit, err := systemd.NewTransientService("worker.service", properties)
	if err != nil {
		t.Fatal(err)
	}

	encoded, cleanup, err := encodeTransient(unit)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup == nil {
		t.Fatal("encodeTransient() returned nil cleanup")
	}
	wantWithoutFD := []Property{
		{Name: "Description", Value: "worker"},
		{Name: "Slice", Value: "workload.slice"},
		{Name: "MemoryMax", Value: uint64(0)},
		{Name: "CPUQuotaPerSecUSec", Value: uint64(1500)},
		{Name: "After", Value: []string{"network.target"}},
		{Name: "Wants", Value: []string{"metrics.service"}},
		{Name: "Requires", Value: []string{"database.service"}},
		{Name: "ExecStart", Value: []ExecCommand{{Path: "/usr/bin/worker", Args: []string{"worker", "--serve"}, IgnoreFailure: true}}},
		{Name: "Environment", Value: []string{"A_FIRST=a", "Z_LAST=z"}},
		{Name: "WorkingDirectory", Value: "/srv/worker"},
		{Name: "User", Value: "worker"},
		{Name: "Group", Value: "worker"},
		{Name: "Restart", Value: "on-failure"},
		{Name: "TimeoutStartUSec", Value: uint64(0)},
		{Name: "TimeoutStopUSec", Value: uint64(3_000_000)},
		{Name: "FileDescriptorStoreMax", Value: uint32(0)},
	}
	if len(encoded) != len(wantWithoutFD)+1 {
		t.Fatalf("encoded properties = %#v", encoded)
	}
	if !reflect.DeepEqual(encoded[:len(wantWithoutFD)], wantWithoutFD) {
		t.Fatalf("encoded properties = %#v, want prefix %#v", encoded, wantWithoutFD)
	}
	descriptors, ok := encoded[len(encoded)-1].Value.([]NamedFileDescriptor)
	if encoded[len(encoded)-1].Name != "ExtraFileDescriptors" || !ok || len(descriptors) != 1 {
		t.Fatalf("descriptor property = %#v", encoded[len(encoded)-1])
	}
	duplicate := int(descriptors[0].Descriptor)
	if descriptors[0].Name != "http" || duplicate == read {
		t.Fatalf("encoded descriptor = %#v, original %d", descriptors[0], read)
	}
	if err := descriptorOpen(duplicate); err != nil {
		t.Fatalf("duplicate is not open before cleanup: %v", err)
	}
	closeOnExec, err := descriptorCloseOnExec(duplicate)
	if err != nil {
		t.Fatalf("inspect duplicate flags: %v", err)
	}
	if !closeOnExec {
		t.Fatal("duplicate can leak across exec")
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if err := descriptorOpen(duplicate); err == nil {
		t.Fatal("duplicate remained open after cleanup")
	}
	if err := descriptorOpen(read); err != nil {
		t.Fatalf("caller descriptor was closed: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("second cleanup = %v", err)
	}
}

// FR-SYSD-11, NFR-SYSD-06
func TestEncodeTransientScopeUsesUnsignedProcessIDs(t *testing.T) {
	t.Parallel()

	memory := uint64(2048)
	unit, err := systemd.NewTransientScope("session.scope", systemd.ScopeProperties{
		UnitProperties: systemd.UnitProperties{Description: "session", MemoryMaxBytes: &memory},
		PIDs:           []int{1, 2147483647},
	})
	if err != nil {
		t.Fatal(err)
	}
	properties, cleanup, err := encodeTransient(unit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup() = %v", err)
		}
	})
	want := []Property{
		{Name: "Description", Value: "session"},
		{Name: "MemoryMax", Value: uint64(2048)},
		{Name: "PIDs", Value: []uint32{1, 2147483647}},
	}
	if !reflect.DeepEqual(properties, want) {
		t.Fatalf("encodeTransient() = %#v, want %#v", properties, want)
	}
}

// FR-SYSD-11, NFR-SYSD-06
func TestEncodeTransientOmitsUnsetOptionalProperties(t *testing.T) {
	t.Parallel()

	unit, err := systemd.NewTransientService("worker.service", systemd.ServiceProperties{
		ExecStart: []systemd.ExecCommand{{Path: "/bin/true", Args: []string{"true"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	properties, cleanup, err := encodeTransient(unit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup() = %v", err)
		}
	})
	want := []Property{{
		Name: "ExecStart", Value: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}},
	}}
	if !reflect.DeepEqual(properties, want) {
		t.Fatalf("encodeTransient() = %#v, want %#v", properties, want)
	}
}

func pipeDescriptors() (int, int, error) {
	var descriptors [2]int
	if err := syscall.Pipe(descriptors[:]); err != nil {
		return 0, 0, err
	}
	return descriptors[0], descriptors[1], nil
}

func descriptorOpen(descriptor int) error {
	var status syscall.Stat_t
	return syscall.Fstat(descriptor, &status)
}

func descriptorCloseOnExec(descriptor int) (bool, error) {
	flags, _, err := syscall.Syscall(syscall.SYS_FCNTL, uintptr(descriptor), uintptr(syscall.F_GETFD), 0)
	if err != 0 {
		return false, err
	}
	return flags&syscall.FD_CLOEXEC != 0, nil
}
