package systemd

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrInvalidProperties reports an invalid transient-unit definition.
var ErrInvalidProperties = errors.New("systemd: invalid transient properties")

// FileDescriptor identifies one descriptor passed to a transient unit. The
// caller retains ownership of Number unless an adapter documents otherwise.
type FileDescriptor struct {
	Name   string
	Number int
}

// Validate checks the descriptor number and activation-safe name.
func (descriptor FileDescriptor) Validate() error {
	if descriptor.Number < 0 {
		return fmt.Errorf("%w: negative file descriptor", ErrInvalidProperties)
	}
	if !validFileDescriptorName(descriptor.Name) {
		return fmt.Errorf("%w: invalid file descriptor name %q", ErrInvalidProperties, descriptor.Name)
	}
	return nil
}

// ExecCommand is one executable path and argument vector. Args must include
// argv[0]; it need not equal the executable path or basename.
type ExecCommand struct {
	Path          string
	Args          []string
	IgnoreFailure bool
}

// Validate checks the executable path and argument vector.
func (command ExecCommand) Validate() error {
	if !strings.HasPrefix(command.Path, "/") {
		return fmt.Errorf("%w: executable path is not absolute", ErrInvalidProperties)
	}
	if err := validatePropertyText(command.Path, false); err != nil {
		return fmt.Errorf("%w: executable path: %v", ErrInvalidProperties, err)
	}
	if len(command.Args) == 0 {
		return fmt.Errorf("%w: executable has no argv", ErrInvalidProperties)
	}
	for index, argument := range command.Args {
		if err := validatePropertyText(argument, true); err != nil {
			return fmt.Errorf("%w: argument %d: %v", ErrInvalidProperties, index, err)
		}
	}
	return nil
}

// RestartPolicy controls automatic service restarts.
type RestartPolicy string

const (
	RestartNo         RestartPolicy = "no"
	RestartAlways     RestartPolicy = "always"
	RestartOnSuccess  RestartPolicy = "on-success"
	RestartOnFailure  RestartPolicy = "on-failure"
	RestartOnAbnormal RestartPolicy = "on-abnormal"
	RestartOnAbort    RestartPolicy = "on-abort"
	RestartOnWatchdog RestartPolicy = "on-watchdog"
)

// Validate checks the restart policy. The zero value means RestartNo.
func (policy RestartPolicy) Validate() error {
	switch policy {
	case "", RestartNo, RestartAlways, RestartOnSuccess, RestartOnFailure, RestartOnAbnormal, RestartOnAbort, RestartOnWatchdog:
		return nil
	default:
		return fmt.Errorf("%w: invalid restart policy %q", ErrInvalidProperties, policy)
	}
}

// UnitProperties contains properties shared by transient services and scopes.
// Pointer-valued limits distinguish an explicit zero from an omitted value.
type UnitProperties struct {
	Description            string
	Slice                  UnitName
	MemoryMaxBytes         *uint64
	CPUQuotaPercent        *float64
	FileDescriptorStoreMax *uint64
	FileDescriptors        []FileDescriptor
	After                  []UnitName
	Wants                  []UnitName
	Requires               []UnitName
}

// Validate checks common transient-unit properties.
func (properties UnitProperties) Validate() error {
	if err := validatePropertyText(properties.Description, true); err != nil {
		return fmt.Errorf("%w: description: %v", ErrInvalidProperties, err)
	}
	if properties.Slice != "" {
		if err := validateUnitName(string(properties.Slice)); err != nil || !strings.HasSuffix(string(properties.Slice), ".slice") {
			return fmt.Errorf("%w: invalid slice %q", ErrInvalidProperties, properties.Slice)
		}
	}
	if properties.CPUQuotaPercent != nil && (*properties.CPUQuotaPercent <= 0 || math.IsNaN(*properties.CPUQuotaPercent) || math.IsInf(*properties.CPUQuotaPercent, 0)) {
		return fmt.Errorf("%w: CPU quota must be finite and positive", ErrInvalidProperties)
	}
	seenDescriptorNames := make(map[string]struct{}, len(properties.FileDescriptors))
	for _, descriptor := range properties.FileDescriptors {
		if err := descriptor.Validate(); err != nil {
			return err
		}
		if _, exists := seenDescriptorNames[descriptor.Name]; exists {
			return fmt.Errorf("%w: duplicate file descriptor name %q", ErrInvalidProperties, descriptor.Name)
		}
		seenDescriptorNames[descriptor.Name] = struct{}{}
	}
	for _, group := range []struct {
		name   string
		values []UnitName
	}{
		{name: "After", values: properties.After},
		{name: "Wants", values: properties.Wants},
		{name: "Requires", values: properties.Requires},
	} {
		if err := validateDependencies(group.values); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidProperties, group.name, err)
		}
	}
	return nil
}

// Clone returns an independently owned copy of the properties.
func (properties UnitProperties) Clone() UnitProperties {
	clone := properties
	clone.MemoryMaxBytes = clonePointer(properties.MemoryMaxBytes)
	clone.CPUQuotaPercent = clonePointer(properties.CPUQuotaPercent)
	clone.FileDescriptorStoreMax = clonePointer(properties.FileDescriptorStoreMax)
	clone.FileDescriptors = slices.Clone(properties.FileDescriptors)
	clone.After = slices.Clone(properties.After)
	clone.Wants = slices.Clone(properties.Wants)
	clone.Requires = slices.Clone(properties.Requires)
	return clone
}

// ServiceProperties describes a transient service.
type ServiceProperties struct {
	UnitProperties
	ExecStart        []ExecCommand
	Environment      map[string]string
	WorkingDirectory string
	User             string
	Group            string
	Restart          RestartPolicy
	TimeoutStart     time.Duration
	TimeoutStop      time.Duration
}

// Validate checks all transient service properties.
func (properties ServiceProperties) Validate() error {
	if err := properties.UnitProperties.Validate(); err != nil {
		return err
	}
	if len(properties.ExecStart) == 0 {
		return fmt.Errorf("%w: ExecStart is required", ErrInvalidProperties)
	}
	for index, command := range properties.ExecStart {
		if err := command.Validate(); err != nil {
			return fmt.Errorf("%w: ExecStart %d: %v", ErrInvalidProperties, index, err)
		}
	}
	for _, key := range sortedMapKeys(properties.Environment) {
		if !validEnvironmentKey(key) {
			return fmt.Errorf("%w: invalid environment key %q", ErrInvalidProperties, key)
		}
		if err := validateEnvironmentValue(properties.Environment[key]); err != nil {
			return fmt.Errorf("%w: environment %q: %v", ErrInvalidProperties, key, err)
		}
	}
	if properties.WorkingDirectory != "" {
		if !strings.HasPrefix(properties.WorkingDirectory, "/") {
			return fmt.Errorf("%w: working directory is not absolute", ErrInvalidProperties)
		}
		if err := validatePropertyText(properties.WorkingDirectory, false); err != nil {
			return fmt.Errorf("%w: working directory: %v", ErrInvalidProperties, err)
		}
	}
	if err := validateOptionalIdentity(properties.User); err != nil {
		return fmt.Errorf("%w: user: %v", ErrInvalidProperties, err)
	}
	if err := validateOptionalIdentity(properties.Group); err != nil {
		return fmt.Errorf("%w: group: %v", ErrInvalidProperties, err)
	}
	if err := properties.Restart.Validate(); err != nil {
		return err
	}
	if properties.TimeoutStart < 0 || properties.TimeoutStop < 0 {
		return fmt.Errorf("%w: timeouts cannot be negative", ErrInvalidProperties)
	}
	return nil
}

// Clone returns an independently owned copy of the properties.
func (properties ServiceProperties) Clone() ServiceProperties {
	clone := properties
	clone.UnitProperties = properties.UnitProperties.Clone()
	clone.ExecStart = make([]ExecCommand, len(properties.ExecStart))
	for index, command := range properties.ExecStart {
		clone.ExecStart[index] = command
		clone.ExecStart[index].Args = slices.Clone(command.Args)
	}
	clone.Environment = maps.Clone(properties.Environment)
	return clone
}

// ScopeProperties describes a transient scope and the processes it adopts.
type ScopeProperties struct {
	UnitProperties
	PIDs []int
}

// Validate checks all transient scope properties.
func (properties ScopeProperties) Validate() error {
	if err := properties.UnitProperties.Validate(); err != nil {
		return err
	}
	if len(properties.PIDs) == 0 {
		return fmt.Errorf("%w: at least one PID is required", ErrInvalidProperties)
	}
	seen := make(map[int]struct{}, len(properties.PIDs))
	for _, processID := range properties.PIDs {
		if processID <= 0 || int64(processID) > math.MaxInt32 {
			return fmt.Errorf("%w: PID must be in the Linux pid_t range", ErrInvalidProperties)
		}
		if _, exists := seen[processID]; exists {
			return fmt.Errorf("%w: duplicate PID %d", ErrInvalidProperties, processID)
		}
		seen[processID] = struct{}{}
	}
	return nil
}

// Clone returns an independently owned copy of the properties.
func (properties ScopeProperties) Clone() ScopeProperties {
	clone := properties
	clone.UnitProperties = properties.UnitProperties.Clone()
	clone.PIDs = slices.Clone(properties.PIDs)
	return clone
}

// TransientUnit contains exactly one service or scope definition.
type TransientUnit struct {
	Name    UnitName
	Service *ServiceProperties
	Scope   *ScopeProperties
}

// NewTransientService validates and owns a transient service definition.
func NewTransientService(name UnitName, properties ServiceProperties) (TransientUnit, error) {
	owned := properties.Clone()
	unit := TransientUnit{Name: name, Service: &owned}
	if err := unit.Validate(); err != nil {
		return TransientUnit{}, err
	}
	return unit, nil
}

// NewTransientScope validates and owns a transient scope definition.
func NewTransientScope(name UnitName, properties ScopeProperties) (TransientUnit, error) {
	owned := properties.Clone()
	unit := TransientUnit{Name: name, Scope: &owned}
	if err := unit.Validate(); err != nil {
		return TransientUnit{}, err
	}
	return unit, nil
}

// Validate checks the unit name, kind, and all nested properties.
func (unit TransientUnit) Validate() error {
	if err := validateUnitName(string(unit.Name)); err != nil {
		return fmt.Errorf("%w: name: %v", ErrInvalidProperties, err)
	}
	if (unit.Service == nil) == (unit.Scope == nil) {
		return fmt.Errorf("%w: exactly one service or scope is required", ErrInvalidProperties)
	}
	if unit.Service != nil {
		if !strings.HasSuffix(string(unit.Name), ".service") {
			return fmt.Errorf("%w: service properties require a .service name", ErrInvalidProperties)
		}
		return unit.Service.Validate()
	}
	if !strings.HasSuffix(string(unit.Name), ".scope") {
		return fmt.Errorf("%w: scope properties require a .scope name", ErrInvalidProperties)
	}
	return unit.Scope.Validate()
}

// Clone returns an independently owned copy of the complete transient unit.
func (unit TransientUnit) Clone() TransientUnit {
	clone := TransientUnit{Name: unit.Name}
	if unit.Service != nil {
		service := unit.Service.Clone()
		clone.Service = &service
	}
	if unit.Scope != nil {
		scope := unit.Scope.Clone()
		clone.Scope = &scope
	}
	return clone
}

func validateDependencies(values []UnitName) error {
	seen := make(map[UnitName]struct{}, len(values))
	for _, value := range values {
		if err := validateUnitName(string(value)); err != nil {
			return err
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("duplicate unit %q", value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func validatePropertyText(value string, allowEmpty bool) error {
	if value == "" && !allowEmpty {
		return errors.New("empty value")
	}
	if len(value) > MaxDirectiveValueBytes {
		return fmt.Errorf("value exceeds %d bytes", MaxDirectiveValueBytes)
	}
	if !utf8.ValidString(value) {
		return errors.New("value is not valid UTF-8")
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return errors.New("value contains NUL or newline")
	}
	return nil
}

func validateEnvironmentValue(value string) error {
	if len(value) > MaxDirectiveValueBytes {
		return fmt.Errorf("value exceeds %d bytes", MaxDirectiveValueBytes)
	}
	if !utf8.ValidString(value) {
		return errors.New("value is not valid UTF-8")
	}
	if strings.IndexByte(value, 0) >= 0 {
		return errors.New("value contains NUL")
	}
	return nil
}

func validateOptionalIdentity(value string) error {
	if value == "" {
		return nil
	}
	return validatePropertyText(value, false)
}

func validEnvironmentKey(value string) bool {
	if value == "" || !(asciiLetter(value[0]) || value[0] == '_') {
		return false
	}
	for index := 1; index < len(value); index++ {
		if !asciiLetter(value[index]) && !asciiDigit(value[index]) && value[index] != '_' {
			return false
		}
	}
	return true
}

func validFileDescriptorName(value string) bool {
	if value == "" || len(value) > MaxUnitNameBytes {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if !asciiLetter(character) && !asciiDigit(character) && !strings.ContainsRune("_.-", rune(character)) {
			return false
		}
	}
	return true
}

func sortedMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}
