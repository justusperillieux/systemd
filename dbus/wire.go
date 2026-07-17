package dbus

import (
	"fmt"

	godbus "github.com/godbus/dbus/v5"
)

type wireProperty struct {
	Name  string
	Value godbus.Variant
}

type wireNamedFileDescriptor struct {
	Descriptor godbus.UnixFD
	Name       string
}

type wireAuxiliaryUnit struct {
	Name       string
	Properties []wireProperty
}

func wireProperties(properties []Property) ([]wireProperty, error) {
	encoded := make([]wireProperty, len(properties))
	for index, property := range properties {
		value, err := wireValue(property.Value)
		if err != nil {
			return nil, fmt.Errorf("property %q: %w", property.Name, err)
		}
		variant, err := makeVariant(value)
		if err != nil {
			return nil, fmt.Errorf("property %q: %w", property.Name, err)
		}
		encoded[index] = wireProperty{Name: property.Name, Value: variant}
	}
	return encoded, nil
}

func wireAuxiliaryUnits(units []AuxiliaryUnit) ([]wireAuxiliaryUnit, error) {
	encoded := make([]wireAuxiliaryUnit, len(units))
	for index, unit := range units {
		properties, err := wireProperties(unit.Properties)
		if err != nil {
			return nil, fmt.Errorf("auxiliary unit %q: %w", unit.Name, err)
		}
		encoded[index] = wireAuxiliaryUnit{Name: unit.Name, Properties: properties}
	}
	return encoded, nil
}

func wireValue(value any) (any, error) {
	switch value := value.(type) {
	case ObjectPath:
		return godbus.ObjectPath(value), nil
	case UnixFD:
		return godbus.UnixFD(value), nil
	case []NamedFileDescriptor:
		encoded := make([]wireNamedFileDescriptor, len(value))
		for index, descriptor := range value {
			encoded[index] = wireNamedFileDescriptor{
				Name: descriptor.Name, Descriptor: godbus.UnixFD(descriptor.Descriptor),
			}
		}
		return encoded, nil
	case []Property:
		return wireProperties(value)
	case []AuxiliaryUnit:
		return wireAuxiliaryUnits(value)
	default:
		return value, nil
	}
}

func wireArguments(arguments []any) ([]any, error) {
	encoded := make([]any, len(arguments))
	for index, argument := range arguments {
		value, err := wireValue(argument)
		if err != nil {
			return nil, fmt.Errorf("argument %d: %w", index, err)
		}
		encoded[index] = value
	}
	return encoded, nil
}

func makeVariant(value any) (variant godbus.Variant, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("value is not representable on D-Bus: %v", recovered)
		}
	}()
	return godbus.MakeVariant(value), nil
}

func unwrapValues(values []any) ([]any, error) {
	unwrapped := make([]any, len(values))
	for index, value := range values {
		converted, err := unwrapValue(value)
		if err != nil {
			return nil, fmt.Errorf("value %d: %w", index, err)
		}
		unwrapped[index] = converted
	}
	return unwrapped, nil
}

func unwrapValue(value any) (any, error) {
	switch value := value.(type) {
	case godbus.Variant:
		return unwrapValue(value.Value())
	case godbus.ObjectPath:
		if !value.IsValid() {
			return nil, fmt.Errorf("%w: invalid object path %q", ErrMalformedReply, value)
		}
		return ObjectPath(value), nil
	case map[string]godbus.Variant:
		unwrapped := make(map[string]any, len(value))
		for key, variant := range value {
			converted, err := unwrapValue(variant)
			if err != nil {
				return nil, fmt.Errorf("property %q: %w", key, err)
			}
			unwrapped[key] = converted
		}
		return unwrapped, nil
	case []godbus.Variant:
		unwrapped := make([]any, len(value))
		for index, variant := range value {
			converted, err := unwrapValue(variant)
			if err != nil {
				return nil, fmt.Errorf("variant %d: %w", index, err)
			}
			unwrapped[index] = converted
		}
		return unwrapped, nil
	case []any:
		return unwrapValues(value)
	default:
		return value, nil
	}
}

type dbusNamedError struct {
	name  string
	cause error
}

func newNamedDBusError(name string, cause error) *dbusNamedError {
	return &dbusNamedError{name: name, cause: cause}
}

func (err *dbusNamedError) Error() string {
	return err.cause.Error()
}

func (err *dbusNamedError) Unwrap() error {
	return err.cause
}

func (err *dbusNamedError) DBusErrorName() string {
	return err.name
}
