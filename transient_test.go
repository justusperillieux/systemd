package systemd

import (
	"errors"
	"math"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestServicePropertiesRequireExecStart(t *testing.T) {
	t.Parallel()

	if err := (ServiceProperties{}).Validate(); !errors.Is(err, ErrInvalidProperties) {
		t.Fatalf("Validate() = %v, want %v", err, ErrInvalidProperties)
	}
}

func TestServicePropertiesValidateSupportedFields(t *testing.T) {
	t.Parallel()

	memoryMax := uint64(1 << 30)
	cpuQuota := 250.5
	fdStoreMax := uint64(8)
	properties := ServiceProperties{
		UnitProperties: UnitProperties{
			Description:            "worker service",
			Slice:                  UnitName("workload.slice"),
			MemoryMaxBytes:         &memoryMax,
			CPUQuotaPercent:        &cpuQuota,
			FileDescriptorStoreMax: &fdStoreMax,
			FileDescriptors:        []FileDescriptor{{Name: "listener", Number: 3}},
			After:                  []UnitName{UnitName("network.target")},
			Wants:                  []UnitName{UnitName("network.target")},
			Requires:               []UnitName{UnitName("data.mount")},
		},
		ExecStart:        []ExecCommand{{Path: "/usr/bin/worker", Args: []string{"worker", "--serve"}}},
		Environment:      map[string]string{"MODE": "production"},
		WorkingDirectory: "/srv/worker",
		User:             "worker",
		Group:            "worker",
		Restart:          RestartOnFailure,
		TimeoutStart:     30 * time.Second,
		TimeoutStop:      15 * time.Second,
	}
	if err := properties.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestServicePropertiesRejectInvalidFields(t *testing.T) {
	t.Parallel()

	valid := ServiceProperties{ExecStart: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}}
	negative := -time.Second
	zeroQuota := 0.0
	negativeQuota := -1.0
	nanQuota := math.NaN()
	infiniteQuota := math.Inf(1)

	tests := map[string]func(*ServiceProperties){
		"relative executable": func(value *ServiceProperties) { value.ExecStart[0].Path = "bin/true" },
		"empty argv":          func(value *ServiceProperties) { value.ExecStart[0].Args = nil },
		"environment key":     func(value *ServiceProperties) { value.Environment = map[string]string{"BAD-KEY": "x"} },
		"environment value":   func(value *ServiceProperties) { value.Environment = map[string]string{"GOOD": "bad\x00"} },
		"working directory":   func(value *ServiceProperties) { value.WorkingDirectory = "relative" },
		"user":                func(value *ServiceProperties) { value.User = "bad\nuser" },
		"group":               func(value *ServiceProperties) { value.Group = "bad\x00group" },
		"restart":             func(value *ServiceProperties) { value.Restart = "sometimes" },
		"timeout start":       func(value *ServiceProperties) { value.TimeoutStart = negative },
		"timeout stop":        func(value *ServiceProperties) { value.TimeoutStop = negative },
		"slice suffix":        func(value *ServiceProperties) { value.Slice = UnitName("demo.service") },
		"description":         func(value *ServiceProperties) { value.Description = "bad\ntext" },
		"zero CPU quota":      func(value *ServiceProperties) { value.CPUQuotaPercent = &zeroQuota },
		"negative CPU quota":  func(value *ServiceProperties) { value.CPUQuotaPercent = &negativeQuota },
		"NaN CPU quota":       func(value *ServiceProperties) { value.CPUQuotaPercent = &nanQuota },
		"infinite CPU quota":  func(value *ServiceProperties) { value.CPUQuotaPercent = &infiniteQuota },
		"file descriptor": func(value *ServiceProperties) {
			value.FileDescriptors = []FileDescriptor{{Name: "bad:name", Number: 3}}
		},
		"duplicate fd name": func(value *ServiceProperties) {
			value.FileDescriptors = []FileDescriptor{{Name: "fd", Number: 3}, {Name: "fd", Number: 4}}
		},
		"dependency": func(value *ServiceProperties) { value.After = []UnitName{UnitName("invalid")} },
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

func TestTransientServiceOwnsProperties(t *testing.T) {
	t.Parallel()

	memoryMax := uint64(1024)
	cpuQuota := 25.0
	fdStoreMax := uint64(2)
	properties := ServiceProperties{
		UnitProperties: UnitProperties{
			Description:            "original",
			MemoryMaxBytes:         &memoryMax,
			CPUQuotaPercent:        &cpuQuota,
			FileDescriptorStoreMax: &fdStoreMax,
			FileDescriptors:        []FileDescriptor{{Name: "input", Number: 3}},
			After:                  []UnitName{UnitName("network.target")},
		},
		ExecStart:   []ExecCommand{{Path: "/bin/demo", Args: []string{"demo", "original"}}},
		Environment: map[string]string{"KEY": "original"},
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
	cpuQuota = 50
	fdStoreMax = 4

	want := ServiceProperties{
		UnitProperties: UnitProperties{
			Description:            "original",
			MemoryMaxBytes:         uint64Pointer(1024),
			CPUQuotaPercent:        float64Pointer(25),
			FileDescriptorStoreMax: uint64Pointer(2),
			FileDescriptors:        []FileDescriptor{{Name: "input", Number: 3}},
			After:                  []UnitName{UnitName("network.target")},
		},
		ExecStart:   []ExecCommand{{Path: "/bin/demo", Args: []string{"demo", "original"}}},
		Environment: map[string]string{"KEY": "original"},
	}
	if unit.Service == nil || !reflect.DeepEqual(*unit.Service, want) {
		t.Fatalf("owned service = %#v, want %#v", unit.Service, want)
	}
	if err := unit.Validate(); err != nil {
		t.Fatal(err)
	}
}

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

func TestTransientUnitRequiresMatchingSingleKind(t *testing.T) {
	t.Parallel()

	service := ServiceProperties{ExecStart: []ExecCommand{{Path: "/bin/true", Args: []string{"true"}}}}
	scope := ScopeProperties{PIDs: []int{42}}
	tests := map[string]TransientUnit{
		"neither":        {Name: UnitName("demo.service")},
		"both":           {Name: UnitName("demo.service"), Service: &service, Scope: &scope},
		"service suffix": {Name: UnitName("demo.scope"), Service: &service},
		"scope suffix":   {Name: UnitName("demo.service"), Scope: &scope},
		"invalid name":   {Name: UnitName("invalid"), Service: &service},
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
}

func uint64Pointer(value uint64) *uint64    { return &value }
func float64Pointer(value float64) *float64 { return &value }
