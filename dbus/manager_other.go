//go:build !linux

package dbus

import systemd "github.com/justusperillieux/systemd"

// New reports that the native systemd D-Bus adapter is unavailable.
func New(Connector) (systemd.Manager, error) {
	return nil, systemd.ErrUnsupportedPlatform
}
