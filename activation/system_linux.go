//go:build linux

package activation

import (
	"encoding/binary"
	"errors"
	"os"

	"golang.org/x/sys/unix"

	"github.com/justusperillieux/systemd/custody"
)

type systemEnvironment struct{}

func (systemEnvironment) LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }
func (systemEnvironment) Unsetenv(key string) error           { return os.Unsetenv(key) }

// FromSystem receives activation descriptors from the current Linux process
// environment.
func FromSystem() (*Listeners, error) {
	operations, err := custody.SystemOperations()
	if err != nil {
		return nil, err
	}
	return fromEnvironment(
		systemEnvironment{},
		currentProcessIdentity(),
		operations,
		transferPolicy{prepare: markCloseOnExec, consumeSources: true},
	)
}

func currentProcessIdentity() ProcessIdentity {
	identity := ProcessIdentity{ProcessID: os.Getpid()}
	descriptor, err := unix.PidfdOpen(identity.ProcessID, 0)
	if err != nil {
		return identity
	}
	// The pidfd only serves this best-effort identity probe; a failed close
	// cannot change the identity that is returned.
	defer func() { _ = unix.Close(descriptor) }()
	if handle, _, handleErr := unix.NameToHandleAt(descriptor, "", unix.AT_EMPTY_PATH); handleErr == nil {
		if bytes := handle.Bytes(); len(bytes) >= 8 {
			pidfdID := binary.NativeEndian.Uint64(bytes)
			identity.PIDFDID = &pidfdID
		}
		return identity
	} else if !pidfdHandleFallbackAllowed(handleErr) {
		return identity
	}
	var status unix.Stat_t
	if err := unix.Fstat(descriptor, &status); err != nil {
		return identity
	}
	pidfdID := uint64(status.Ino)
	identity.PIDFDID = &pidfdID
	return identity
}

func pidfdHandleFallbackAllowed(err error) bool {
	return errors.Is(err, unix.ENOSYS) ||
		errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.EPERM) ||
		errors.Is(err, unix.EACCES) ||
		errors.Is(err, unix.EOVERFLOW) ||
		errors.Is(err, unix.EINVAL)
}

func markCloseOnExec(descriptors []custody.Descriptor) error {
	var result error
	for _, descriptor := range descriptors {
		flags, err := unix.FcntlInt(uintptr(descriptor.Number), unix.F_GETFD, 0)
		if err == nil && flags&unix.FD_CLOEXEC == 0 {
			_, err = unix.FcntlInt(uintptr(descriptor.Number), unix.F_SETFD, flags|unix.FD_CLOEXEC)
		}
		result = errors.Join(result, err)
	}
	return result
}
