//go:build !linux

package notify

import systemd "github.com/justusperillieux/systemd"

// NewSystem reports that systemd notification sockets are unavailable.
func NewSystem() (*Client, error) {
	return nil, systemd.ErrUnsupportedPlatform
}
