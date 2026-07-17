//go:build !linux && !darwin

package dbus

import systemd "github.com/justusschock/go-systemd"

func encodeTransient(systemd.TransientUnit) ([]Property, func() error, error) {
	return nil, nil, systemd.ErrUnsupportedPlatform
}
