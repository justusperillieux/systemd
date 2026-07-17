//go:build linux

package dbus

import godbus "github.com/godbus/dbus/v5"

// ConnectSystemBus opens the host system bus using godbus. The caller owns the
// returned transport.
func ConnectSystemBus() (Bus, error) {
	connection, err := godbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return newGodBus(&liveGodConnection{connection: connection}), nil
}
