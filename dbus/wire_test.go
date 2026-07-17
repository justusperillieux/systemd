package dbus

import (
	"errors"
	"reflect"
	"testing"

	godbus "github.com/godbus/dbus/v5"
	systemd "github.com/justusschock/go-systemd"
)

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
	if got := properties[2].Value.Signature().String(); got != "a(sh)" {
		t.Fatalf("ExtraFileDescriptors signature = %q, want %q", got, "a(sh)")
	}

	auxiliaries, err := wireAuxiliaryUnits([]AuxiliaryUnit{{Name: "helper.service", Properties: []Property{{Name: "Description", Value: "helper"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := godbus.SignatureOf(auxiliaries).String(); got != "a(sa(sv))" {
		t.Fatalf("auxiliary signature = %q, want %q", got, "a(sa(sv))")
	}
}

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
