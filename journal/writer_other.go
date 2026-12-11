//go:build !linux

package journal

import systemd "github.com/justusperillieux/systemd"

// New reports that journald's native socket is unavailable.
func New() (*Writer, error) {
	return nil, systemd.ErrUnsupportedPlatform
}
