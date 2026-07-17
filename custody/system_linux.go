//go:build linux

package custody

import "golang.org/x/sys/unix"

type systemOperations struct{}

// SystemOperations returns Linux descriptor operations. Duplicates are
// created atomically with close-on-exec enabled.
func SystemOperations() (Operations, error) {
	return systemOperations{}, nil
}

func (systemOperations) DuplicateCloexec(descriptor int) (int, error) {
	return unix.FcntlInt(uintptr(descriptor), unix.F_DUPFD_CLOEXEC, 0)
}

func (systemOperations) Close(descriptor int) error {
	return unix.Close(descriptor)
}
