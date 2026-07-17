//go:build linux

package notify

import "golang.org/x/sys/unix"

// MonotonicMicroseconds implements MonotonicClock with CLOCK_MONOTONIC.
func (SystemClock) MonotonicMicroseconds() (uint64, error) {
	var timestamp unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &timestamp); err != nil {
		return 0, err
	}
	return uint64(timestamp.Sec)*1_000_000 + uint64(timestamp.Nsec)/1_000, nil
}
