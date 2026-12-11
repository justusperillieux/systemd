//go:build linux || darwin

package dbus

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"syscall"
	"time"

	systemd "github.com/justusperillieux/systemd"
)

func encodeTransient(unit systemd.TransientUnit) ([]Property, func() error, error) {
	if err := unit.Validate(); err != nil {
		return nil, nil, err
	}
	properties := encodeUnitProperties(unitProperties(unit))
	var descriptors []int
	if unit.Service != nil {
		serviceProperties, duplicated, err := encodeServiceProperties(*unit.Service)
		if err != nil {
			return nil, nil, errors.Join(err, closeDescriptors(duplicated))
		}
		descriptors = duplicated
		properties = append(properties, serviceProperties...)
	} else {
		processIDs := make([]uint32, len(unit.Scope.PIDs))
		for index, processID := range unit.Scope.PIDs {
			processIDs[index] = uint32(processID)
		}
		properties = append(properties, Property{Name: "PIDs", Value: processIDs})
	}
	var cleanupOnce sync.Once
	var cleanupErr error
	cleanup := func() error {
		cleanupOnce.Do(func() {
			cleanupErr = closeDescriptors(descriptors)
		})
		return cleanupErr
	}
	return properties, cleanup, nil
}

func unitProperties(unit systemd.TransientUnit) systemd.UnitProperties {
	if unit.Service != nil {
		return unit.Service.UnitProperties
	}
	return unit.Scope.UnitProperties
}

func encodeUnitProperties(properties systemd.UnitProperties) []Property {
	encoded := make([]Property, 0, 7)
	if properties.Description != "" {
		encoded = append(encoded, Property{Name: "Description", Value: properties.Description})
	}
	if properties.Slice != "" {
		encoded = append(encoded, Property{Name: "Slice", Value: string(properties.Slice)})
	}
	if properties.MemoryMaxBytes != nil {
		encoded = append(encoded, Property{Name: "MemoryMax", Value: *properties.MemoryMaxBytes})
	}
	if properties.CPUQuotaPerSecond != nil {
		encoded = append(encoded, Property{
			Name: "CPUQuotaPerSecUSec", Value: uint64(*properties.CPUQuotaPerSecond / time.Microsecond),
		})
	}
	for _, dependency := range []struct {
		name   string
		values []systemd.UnitName
	}{
		{name: "After", values: properties.After},
		{name: "Wants", values: properties.Wants},
		{name: "Requires", values: properties.Requires},
	} {
		if len(dependency.values) == 0 {
			continue
		}
		values := make([]string, len(dependency.values))
		for index, value := range dependency.values {
			values[index] = string(value)
		}
		encoded = append(encoded, Property{Name: dependency.name, Value: values})
	}
	return encoded
}

func encodeServiceProperties(properties systemd.ServiceProperties) ([]Property, []int, error) {
	commands := make([]ExecCommand, len(properties.ExecStart))
	for index, command := range properties.ExecStart {
		commands[index] = ExecCommand{
			Path: command.Path, Args: append([]string(nil), command.Args...), IgnoreFailure: command.IgnoreFailure,
		}
	}
	encoded := []Property{{Name: "ExecStart", Value: commands}}
	if len(properties.Environment) != 0 {
		keys := make([]string, 0, len(properties.Environment))
		for key := range properties.Environment {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		environment := make([]string, len(keys))
		for index, key := range keys {
			environment[index] = key + "=" + properties.Environment[key]
		}
		encoded = append(encoded, Property{Name: "Environment", Value: environment})
	}
	for _, optional := range []struct {
		name  string
		value string
	}{
		{name: "WorkingDirectory", value: properties.WorkingDirectory},
		{name: "User", value: properties.User},
		{name: "Group", value: properties.Group},
		{name: "Restart", value: string(properties.Restart)},
	} {
		if optional.value != "" {
			encoded = append(encoded, Property{Name: optional.name, Value: optional.value})
		}
	}
	for _, timeout := range []struct {
		name  string
		value *time.Duration
	}{
		{name: "TimeoutStartUSec", value: properties.TimeoutStart},
		{name: "TimeoutStopUSec", value: properties.TimeoutStop},
	} {
		if timeout.value != nil {
			encoded = append(encoded, Property{Name: timeout.name, Value: uint64(*timeout.value / time.Microsecond)})
		}
	}
	if properties.FileDescriptorStoreMax != nil {
		encoded = append(encoded, Property{Name: "FileDescriptorStoreMax", Value: *properties.FileDescriptorStoreMax})
	}
	if len(properties.FileDescriptors) == 0 {
		return encoded, nil, nil
	}
	named := make([]NamedFileDescriptor, 0, len(properties.FileDescriptors))
	duplicated := make([]int, 0, len(properties.FileDescriptors))
	for _, descriptor := range properties.FileDescriptors {
		syscall.ForkLock.RLock()
		duplicate, err := syscall.Dup(descriptor.Number)
		if err == nil {
			syscall.CloseOnExec(duplicate)
		}
		syscall.ForkLock.RUnlock()
		if err != nil {
			return nil, duplicated, fmt.Errorf("duplicate descriptor %q: %w", descriptor.Name, err)
		}
		duplicated = append(duplicated, duplicate)
		named = append(named, NamedFileDescriptor{Name: descriptor.Name, Descriptor: UnixFD(duplicate)})
	}
	encoded = append(encoded, Property{Name: "ExtraFileDescriptors", Value: named})
	return encoded, duplicated, nil
}

func closeDescriptors(descriptors []int) error {
	var result error
	for _, descriptor := range descriptors {
		if err := syscall.Close(descriptor); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}
