//go:build linux

package dbus

import systemd "github.com/justusperillieux/systemd"

// New opens a D-Bus transport and constructs a systemd manager around it.
func New(connector Connector) (systemd.Manager, error) {
	if connector == nil {
		return nil, ErrInvalidConnector
	}
	bus, err := connector()
	if err != nil {
		return nil, err
	}
	manager, managerErr := NewWithBus(bus)
	if managerErr != nil {
		return nil, managerErr
	}
	return manager, nil
}
