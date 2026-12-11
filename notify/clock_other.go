//go:build !linux

package notify

import systemd "github.com/justusperillieux/systemd"

// MonotonicMicroseconds reports that the native monotonic integration is not
// available on this platform.
func (SystemClock) MonotonicMicroseconds() (uint64, error) {
	return 0, systemd.ErrUnsupportedPlatform
}
