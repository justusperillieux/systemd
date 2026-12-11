//go:build !linux && !darwin

package dbus

import systemd "github.com/justusperillieux/systemd"

func encodeTransient(systemd.TransientUnit) ([]Property, func() error, error) {
	return nil, nil, systemd.ErrUnsupportedPlatform
}
