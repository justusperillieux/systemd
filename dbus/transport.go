package dbus

import (
	"context"
	"errors"
)

const (
	managerPath         ObjectPath = "/org/freedesktop/systemd1"
	managerInterface               = "org.freedesktop.systemd1.Manager"
	unitInterface                  = "org.freedesktop.systemd1.Unit"
	propertiesInterface            = "org.freedesktop.DBus.Properties"
)

var (
	// ErrInvalidConnector reports a nil D-Bus connector.
	ErrInvalidConnector = errors.New("systemd dbus: invalid connector")
	// ErrInvalidBus reports a nil D-Bus transport.
	ErrInvalidBus = errors.New("systemd dbus: invalid bus")
	// ErrMalformedReply reports a reply or signal with the wrong D-Bus shape.
	ErrMalformedReply = errors.New("systemd dbus: malformed reply")
)

// ObjectPath is a D-Bus object path.
type ObjectPath string

// UnixFD is a D-Bus UNIX_FD handle.
type UnixFD int32

// Property is one systemd transient property tuple, encoded as (sv).
type Property struct {
	Name  string
	Value any
}

// ExecCommand is systemd's transient ExecStart tuple, encoded as (sasb).
type ExecCommand struct {
	Path          string
	Args          []string
	IgnoreFailure bool
}

// NamedFileDescriptor is an ExtraFileDescriptors tuple, encoded as (sh).
type NamedFileDescriptor struct {
	Name       string
	Descriptor UnixFD
}

// AuxiliaryUnit is a StartTransientUnit auxiliary definition, encoded as
// (sa(sv)). This adapter does not currently submit auxiliary units.
type AuxiliaryUnit struct {
	Name       string
	Properties []Property
}

// MethodCall is one method invocation on the systemd service.
type MethodCall struct {
	Path      ObjectPath
	Interface string
	Member    string
	Arguments []any
}

// Signal is one D-Bus signal after transport-level variant unwrapping.
type Signal struct {
	Path      ObjectPath
	Interface string
	Member    string
	Body      []any
}

// SignalMatch selects signals by path, interface, and member.
type SignalMatch struct {
	Path      ObjectPath
	Interface string
	Member    string
}

// Subscription owns one installed signal match.
type Subscription interface {
	Close() error
}

// Bus is the narrow D-Bus transport required by Manager. Call results and
// signal bodies contain ordinary Go values with D-Bus variants unwrapped.
type Bus interface {
	Call(context.Context, MethodCall) ([]any, error)
	Subscribe(SignalMatch) (Subscription, <-chan Signal, error)
	Close() error
}

// Connector opens a D-Bus transport. Manager owns a successfully returned
// transport and closes it exactly once.
type Connector func() (Bus, error)

type namedError interface {
	DBusErrorName() string
}
