//go:build !linux

package activation

import systemd "github.com/justusperillieux/systemd"

// FromSystem reports that systemd socket activation is unavailable.
func FromSystem() (*Listeners, error) {
	return nil, systemd.ErrUnsupportedPlatform
}
