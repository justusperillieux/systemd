//go:build !linux

package dbus

import systemd "github.com/justusschock/go-systemd"

// ConnectSystemBus reports that systemd's system bus is unavailable.
func ConnectSystemBus() (Bus, error) {
	return nil, systemd.ErrUnsupportedPlatform
}
