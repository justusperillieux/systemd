package systemd

import (
	"errors"
	"math"
	"reflect"
	"strconv"
	"testing"
	"time"
)

// FR-SYSD-05
func TestServicePropertiesRequireExecStart(t *testing.T) {
	t.Parallel()

	if err := (ServiceProperties{}).Validate(); !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("Validate() = %v, want %v", err, ErrInvalidProperties)
	}
}

// FR-SYSD-05
func TestServicePropertiesValidateSupportedFields(t *testing.T) {
	t.Parallel()

	memoryMax := uint64(1 << 30)
	cpuQuota := 2505 * time.Millisecond
	fdStoreMax := uint32(8)
	timeoutStart := 30 * time.Second
	timeoutStop := 15 * time.Second
	properties := ServiceProperties{
		UnitProperties: UnitProperties{
			Description:       "worker service",
			Slice:             UnitName("workload.slice"),
			MemoryMaxBytes:    &memoryMax,
			CPUQuotaPerSecond: &cpuQuota,
			After:             []UnitName{UnitName("network.target")},
			Wants:             []UnitName{UnitName("network.target")},
			Requires:          []UnitName{UnitName("data.mount")},
		},
		ExecStart:              []ExecCommand{{Path: "/usr/bin/worker", Args: []string{"worker", "--serve"}}},
		Environment:            map[string]string{"MODE": "production"},
		WorkingDirectory:       "/srv/worker",
		User:                   "worker",
		Group:                  "worker",
		Restart:                RestartOnFailure,
		TimeoutStart:           &timeoutStart,
		TimeoutStop:            &timeoutStop,
		FileDescriptorStoreMax: &fdStoreMax,
		FileDescriptors:        []FileDescriptor{{Name: "listener fd#1", Number: 3}},
	}
	if err := properties.Validate(); err != nil {
		t.Fatal(err)
	}
}

// FR-SYSD-05
func TestServicePropertiesRejectInvalidFields(t *testing.T) {
	t.Parallel()

	valid := ServiceProperties{ExecStart: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}}
	negative := -time.Second
	zeroQuota := time.Duration(0)
	subMicrosecondQuota := time.Nanosecond
	subMicrosecondTimeout := time.Nanosecond

	tests := map[string]func(*ServiceProperties){
		"relative executable": func(value *ServiceProperties) { value.ExecStart[0].Path = "bin/true" },
		"empty argv":          func(value *ServiceProperties) { value.ExecStart[0].Args = nil },
		"environment key":     func(value *ServiceProperties) { value.Environment = map[string]string{"BAD-KEY": "x"} },
		"environment value":   func(value *ServiceProperties) { value.Environment = map[string]string{"GOOD": "bad\x00"} },
		"working directory":   func(value *ServiceProperties) { value.WorkingDirectory = "relative" },
		"user":                func(value *ServiceProperties) { value.User = "bad\nuser" },
		"group":               func(value *ServiceProperties) { value.Group = "bad\x00group" },
		"restart":             func(value *ServiceProperties) { value.Restart = "sometimes" },
		"timeout start":       func(value *ServiceProperties) { value.TimeoutStart = &negative },
		"timeout stop":        func(value *ServiceProperties) { value.TimeoutStop = &negative },
		"fractional microsecond timeout": func(value *ServiceProperties) {
			value.TimeoutStart = &subMicrosecondTimeout
		},
		"multiple ExecStart": func(value *ServiceProperties) {
			value.ExecStart = append(value.ExecStart, ExecCommand{Path: "/bin/true", Args: []string{"true"}})
		},
		"slice suffix":        func(value *ServiceProperties) { value.Slice = UnitName("demo.service") },
		"slice template":      func(value *ServiceProperties) { value.Slice = UnitName("demo@.slice") },
		"slice instance":      func(value *ServiceProperties) { value.Slice = UnitName("demo@blue.slice") },
		"slice initial dash":  func(value *ServiceProperties) { value.Slice = UnitName("-demo.slice") },
		"slice trailing dash": func(value *ServiceProperties) { value.Slice = UnitName("demo-.slice") },
		"slice double dash":   func(value *ServiceProperties) { value.Slice = UnitName("demo--child.slice") },
		"description":         func(value *ServiceProperties) { value.Description = "bad\ntext" },
		"zero CPU quota":      func(value *ServiceProperties) { value.CPUQuotaPerSecond = &zeroQuota },
		"negative CPU quota":  func(value *ServiceProperties) { value.CPUQuotaPerSecond = &negative },
		"fractional microsecond CPU quota": func(value *ServiceProperties) {
			value.CPUQuotaPerSecond = &subMicrosecondQuota
		},
		"file descriptor": func(value *ServiceProperties) {
			value.FileDescriptors = []FileDescriptor{{Name: "bad:name", Number: 3}}
		},
		"dependency": func(value *ServiceProperties) { value.After = []UnitName{UnitName("invalid")} },
		"template dependency": func(value *ServiceProperties) {
			value.After = []UnitName{UnitName("demo@.service")}
		},
		"duplicate dependency": func(value *ServiceProperties) {
			value.Requires = []UnitName{UnitName("a.service"), UnitName("a.service")}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			value := valid.Clone()
			mutate(&value)
			if err := value.Validate(); !errors.Is(err, ErrInvalidProperties) {
				t.Fatalf("Validate() = %v, want %v", err, ErrInvalidProperties)
			}
		})
	}
}

// FR-SYSD-05
func TestServicePropertiesAcceptRootSliceAndRepeatedDescriptorNames(t *testing.T) {
	t.Parallel()

	properties := ServiceProperties{
		UnitProperties: UnitProperties{Slice: UnitName("-.slice")},
		ExecStart:      []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}},
		FileDescriptors: []FileDescriptor{
			{Name: "socket", Number: 3},
			{Name: "socket", Number: 4},
		},
	}
	if err := properties.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

// FR-SYSD-05
func TestServicePropertiesRejectInvalidUserAndGroupNames(t *testing.T) {
	t.Parallel()

	valid := ServiceProperties{ExecStart: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}}
	for _, identity := range []string{"worker", "domain user", "user@example", "dömain\\user", "0", "1000"} {
		properties := valid.Clone()
		properties.User = identity
		properties.Group = identity
		if err := properties.Validate(); err != nil {
			t.Fatalf("Validate(identity=%q) = %v", identity, err)
		}
	}
	for _, identity := range []string{
		"bad/user", "bad:user", " bad", "bad ", ".", "..", "\tbad", "bad\x7f", "01", "65535", "4294967295", "99999999999999999999", "-1",
	} {
		properties := valid.Clone()
		properties.User = identity
		if err := properties.Validate(); !errors.Is(err, ErrInvalidProperties) {
			t.Fatalf("Validate(User=%q) = %v, want %v", identity, err, ErrInvalidProperties)
		}
	}
}

// FR-SYSD-05
func TestFileDescriptorBoundariesMatchSystemdTransport(t *testing.T) {
	t.Parallel()

	if err := (FileDescriptor{Name: "printable name!", Number: math.MaxInt32}).Validate(); err != nil {
		t.Fatal(err)
	}
	if strconv.IntSize > 32 {
		tooLarge := int64(math.MaxInt32) + 1
		if err := (FileDescriptor{Name: "fd", Number: int(tooLarge)}).Validate(); !errors.Is(err, ErrInvalidProperties) {
			t.Fatalf("Validate(Number=%d) = %v, want %v", tooLarge, err, ErrInvalidProperties)
		}
	}
	for _, name := range []string{"", "bad:name", "bad\nname", "bad\x7fname", "café"} {
		if err := (FileDescriptor{Name: name, Number: 3}).Validate(); !errors.Is(err, ErrInvalidProperties) {
			t.Fatalf("Validate(Name=%q) = %v, want %v", name, err, ErrInvalidProperties)
		}
	}

	properties := ServiceProperties{ExecStart: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}}
	properties.FileDescriptors = make([]FileDescriptor, MaxExtraFileDescriptors)
	for index := range properties.FileDescriptors {
		properties.FileDescriptors[index] = FileDescriptor{Name: "fd-" + strconv.Itoa(index), Number: index}
	}
	if err := properties.Validate(); err != nil {
		t.Fatalf("Validate(%d descriptors) = %v", len(properties.FileDescriptors), err)
	}
	properties.FileDescriptors = append(properties.FileDescriptors, FileDescriptor{Name: "too-many", Number: 3})
	if err := properties.Validate(); !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("Validate(%d descriptors) = %v, want %v", len(properties.FileDescriptors), err, ErrInvalidProperties)
	}
}

// FR-SYSD-05
func TestDescriptorPropertiesAreServiceOnly(t *testing.T) {
	t.Parallel()

	typeOfUnit := reflect.TypeOf(UnitProperties{})
	for _, name := range []string{"FileDescriptorStoreMax", "FileDescriptors"} {
		if _, exists := typeOfUnit.FieldByName(name); exists {
			t.Fatalf("UnitProperties exposes service-only field %s", name)
		}
	}
}

// FR-SYSD-06
func TestTransientServiceOwnsProperties(t *testing.T) {
	t.Parallel()

	memoryMax := uint64(1024)
	cpuQuota := 250 * time.Millisecond
	fdStoreMax := uint32(2)
	timeoutStart := time.Duration(0)
	properties := ServiceProperties{
		UnitProperties: UnitProperties{
			Description:       "original",
			MemoryMaxBytes:    &memoryMax,
			CPUQuotaPerSecond: &cpuQuota,
			After:             []UnitName{UnitName("network.target")},
		},
		ExecStart:              []ExecCommand{{Path: "/bin/demo", Args: []string{"demo", "original"}}},
		Environment:            map[string]string{"KEY": "original"},
		TimeoutStart:           &timeoutStart,
		FileDescriptorStoreMax: &fdStoreMax,
		FileDescriptors:        []FileDescriptor{{Name: "input", Number: 3}},
	}
	unit, err := NewTransientService(UnitName("demo.service"), properties)
	if err != nil {
		t.Fatal(err)
	}

	properties.Description = "mutated"
	properties.ExecStart[0].Args[1] = "mutated"
	properties.Environment["KEY"] = "mutated"
	properties.FileDescriptors[0].Name = "mutated"
	properties.After[0] = UnitName("mutated.target")
	memoryMax = 2048
	cpuQuota = time.Second
	fdStoreMax = 4
	timeoutStart = time.Second

	want := ServiceProperties{
		UnitProperties: UnitProperties{
			Description:       "original",
			MemoryMaxBytes:    uint64Pointer(1024),
			CPUQuotaPerSecond: durationPointer(250 * time.Millisecond),
			After:             []UnitName{UnitName("network.target")},
		},
		ExecStart:              []ExecCommand{{Path: "/bin/demo", Args: []string{"demo", "original"}}},
		Environment:            map[string]string{"KEY": "original"},
		TimeoutStart:           durationPointer(0),
		FileDescriptorStoreMax: uint32Pointer(2),
		FileDescriptors:        []FileDescriptor{{Name: "input", Number: 3}},
	}
	if unit.Service == nil || !reflect.DeepEqual(*unit.Service, want) {
		t.Fatalf("owned service = %#v, want %#v", unit.Service, want)
	}
	if err := unit.Validate(); err != nil {
		t.Fatal(err)
	}
}

// FR-SYSD-06
func TestScopePropertiesRequirePositivePIDs(t *testing.T) {
	t.Parallel()

	for _, pids := range [][]int{nil, {}, {0}, {-1}, {42, 42}} {
		if err := (ScopeProperties{PIDs: pids}).Validate(); !errors.Is(err, ErrInvalidProperties) {
			t.Fatalf("Validate(PIDs=%v) = %v, want %v", pids, err, ErrInvalidProperties)
		}
	}
	if err := (ScopeProperties{PIDs: []int{42, 43}}).Validate(); err != nil {
		t.Fatal(err)
	}
	if strconv.IntSize > 32 {
		tooLarge := int64(math.MaxInt32) + 1
		if err := (ScopeProperties{PIDs: []int{int(tooLarge)}}).Validate(); !errors.Is(err, ErrInvalidProperties) {
			t.Fatalf("Validate(PID=%d) = %v, want %v", tooLarge, err, ErrInvalidProperties)
		}
	}
}

// FR-SYSD-06
func TestTransientUnitRequiresMatchingSingleKind(t *testing.T) {
	t.Parallel()

	service := ServiceProperties{ExecStart: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}}
	scope := ScopeProperties{PIDs: []int{42}}
	tests := map[string]TransientUnit{
		"neither":          {Name: UnitName("demo.service")},
		"both":             {Name: UnitName("demo.service"), Service: &service, Scope: &scope},
		"service suffix":   {Name: UnitName("demo.scope"), Service: &service},
		"scope suffix":     {Name: UnitName("demo.service"), Scope: &scope},
		"invalid name":     {Name: UnitName("invalid"), Service: &service},
		"service template": {Name: UnitName("demo@.service"), Service: &service},
		"scope template":   {Name: UnitName("demo@.scope"), Scope: &scope},
		"scope instance":   {Name: UnitName("demo@blue.scope"), Scope: &scope},
	}
	for name, unit := range tests {
		t.Run(name, func(t *testing.T) {
			if err := unit.Validate(); !errors.Is(err, ErrInvalidProperties) {
				t.Fatalf("Validate() = %v, want %v", err, ErrInvalidProperties)
			}
		})
	}

	if _, err := NewTransientService(UnitName("demo.scope"), service); !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("NewTransientService() = %v, want %v", err, ErrInvalidProperties)
	}
	if _, err := NewTransientScope(UnitName("demo.service"), scope); !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("NewTransientScope() = %v, want %v", err, ErrInvalidProperties)
	}
	if _, err := NewTransientScope(UnitName("demo@blue.scope"), scope); !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("NewTransientScope(instance) = %v, want %v", err, ErrInvalidProperties)
	}
}

func uint64Pointer(value uint64) *uint64                 { return &value }
func uint32Pointer(value uint32) *uint32                 { return &value }
func durationPointer(value time.Duration) *time.Duration { return &value }

// FR-SYSD-05 (ADR-0002)
func TestTransientUnitValidationWrapsCause(t *testing.T) {
	t.Parallel()

	err := (TransientUnit{Name: "worker@.service"}).Validate()
	if !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("Validate() = %v, want %v", err, ErrInvalidProperties)
	}
	if !errors.Is(err, ErrInvalidUnitName) {
		t.Fatalf("Validate() = %v, want it to also match %v", err, ErrInvalidUnitName)
	}
}
