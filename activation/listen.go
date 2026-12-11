// Package activation receives, names, and takes independent custody of
// systemd socket-activation descriptors.
package activation

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/justusperillieux/systemd/custody"
)

const (
	// FirstDescriptor is the first descriptor used by systemd socket
	// activation.
	FirstDescriptor = 3
	// UnknownName is assigned when LISTEN_FDNAMES is absent.
	UnknownName = "unknown"
)

var (
	// ErrInvalidEnvironment reports malformed or inconsistent LISTEN_*
	// variables.
	ErrInvalidEnvironment = errors.New("systemd activation: invalid environment")
	// ErrInvalidProcessID reports an invalid current process identifier.
	ErrInvalidProcessID = errors.New("systemd activation: invalid process ID")
	// ErrInvalidOperations reports missing descriptor operations.
	ErrInvalidOperations = errors.New("systemd activation: invalid descriptor operations")
)

var listenEnvironmentKeys = []string{"LISTEN_PID", "LISTEN_PIDFDID", "LISTEN_FDS", "LISTEN_FDNAMES"}

// Environment is the environment access required for socket activation.
type Environment interface {
	LookupEnv(key string) (string, bool)
	Unsetenv(key string) error
}

// ProcessIdentity identifies the intended activation recipient. PIDFDID may
// be nil when the current platform cannot resolve the process's pidfd inode
// identifier.
type ProcessIdentity struct {
	ProcessID int
	PIDFDID   *uint64
}

// Listeners owns close-on-exec duplicates of socket-activation descriptors.
type Listeners struct {
	set *custody.Set
}

// FromEnvironment reads socket-activation variables for processID and always
// scrubs LISTEN_PID, LISTEN_FDS, and LISTEN_FDNAMES. Matching inherited
// descriptors are duplicated with close-on-exec before they are returned.
func FromEnvironment(environment Environment, processID int, operations custody.Operations) (*Listeners, error) {
	return FromEnvironmentWithIdentity(environment, ProcessIdentity{ProcessID: processID}, operations)
}

// FromEnvironmentWithIdentity behaves like FromEnvironment and additionally
// checks LISTEN_PIDFDID when identity contains a resolved pidfd inode ID. It
// always validates and scrubs a present LISTEN_PIDFDID. The caller retains
// ownership of inherited source descriptors.
func FromEnvironmentWithIdentity(environment Environment, identity ProcessIdentity, operations custody.Operations) (*Listeners, error) {
	return fromEnvironment(environment, identity, operations, transferPolicy{})
}

type transferPolicy struct {
	prepare        func([]custody.Descriptor) error
	consumeSources bool
}

func fromEnvironment(environment Environment, identity ProcessIdentity, operations custody.Operations, policy transferPolicy) (*Listeners, error) {
	if environment == nil {
		return nil, ErrInvalidEnvironment
	}
	values := make(map[string]string, len(listenEnvironmentKeys))
	present := make(map[string]bool, len(listenEnvironmentKeys))
	for _, key := range listenEnvironmentKeys {
		values[key], present[key] = environment.LookupEnv(key)
	}

	descriptors, matched, parseErr := parseEnvironment(values, present, identity, operations)
	var set *custody.Set
	transferErr := parseErr
	if transferErr == nil {
		if matched && policy.prepare != nil {
			transferErr = policy.prepare(descriptors)
		}
		if transferErr == nil {
			set, transferErr = custody.Duplicate(operations, descriptors)
		}
	}
	if policy.consumeSources && matched {
		transferErr = errors.Join(transferErr, closeSourceDescriptors(operations, descriptors))
	}
	scrubErr := scrubEnvironment(environment)
	if transferErr != nil || scrubErr != nil {
		var cleanupErr error
		if set != nil {
			cleanupErr = set.Close()
		}
		return nil, errors.Join(transferErr, scrubErr, cleanupErr)
	}
	return &Listeners{set: set}, nil
}

// Descriptors returns an independently allocated metadata snapshot. Its
// descriptor numbers remain borrowed from Listeners; use Duplicate for an
// independently owned set.
func (listeners *Listeners) Descriptors() []custody.Descriptor {
	if listeners == nil || listeners.set == nil {
		return nil
	}
	return listeners.set.Descriptors()
}

// Len returns the number of activated descriptors.
func (listeners *Listeners) Len() int {
	if listeners == nil || listeners.set == nil {
		return 0
	}
	return listeners.set.Len()
}

// Duplicate creates independent custody of all activated descriptors.
func (listeners *Listeners) Duplicate() (*Listeners, error) {
	if listeners == nil || listeners.set == nil {
		return nil, custody.ErrClosed
	}
	set, err := listeners.set.Duplicate()
	if err != nil {
		return nil, err
	}
	return &Listeners{set: set}, nil
}

// Close releases every duplicated descriptor once.
func (listeners *Listeners) Close() error {
	if listeners == nil || listeners.set == nil {
		return nil
	}
	return listeners.set.Close()
}

func parseEnvironment(values map[string]string, present map[string]bool, identity ProcessIdentity, operations custody.Operations) ([]custody.Descriptor, bool, error) {
	if identity.ProcessID <= 0 || int64(identity.ProcessID) > math.MaxInt32 {
		return nil, false, ErrInvalidProcessID
	}
	if operations == nil {
		return nil, false, ErrInvalidOperations
	}
	if !present["LISTEN_PID"] {
		return nil, false, nil
	}
	listenPID, err := strconv.ParseInt(values["LISTEN_PID"], 10, 32)
	if err != nil || listenPID <= 0 {
		return nil, false, errors.Join(ErrInvalidEnvironment, err)
	}
	if int(listenPID) != identity.ProcessID {
		return nil, false, nil
	}

	if present["LISTEN_PIDFDID"] {
		pidfdID, parseErr := strconv.ParseUint(values["LISTEN_PIDFDID"], 10, 64)
		if parseErr != nil {
			return nil, false, errors.Join(ErrInvalidEnvironment, parseErr)
		}
		if identity.PIDFDID != nil && pidfdID != *identity.PIDFDID {
			return nil, false, nil
		}
	}

	if !present["LISTEN_FDS"] {
		return nil, false, nil
	}
	count64, err := strconv.ParseInt(values["LISTEN_FDS"], 10, 32)
	if err != nil || count64 <= 0 || count64 > math.MaxInt32-FirstDescriptor {
		return nil, false, errors.Join(ErrInvalidEnvironment, err)
	}
	count := int(count64)

	names := make([]string, count)
	if present["LISTEN_FDNAMES"] {
		names = strings.Split(values["LISTEN_FDNAMES"], ":")
		if len(names) != count {
			return nil, false, fmt.Errorf("%w: descriptor-name count %d does not match descriptor count %d", ErrInvalidEnvironment, len(names), count)
		}
	} else {
		for index := range names {
			names[index] = UnknownName
		}
	}

	descriptors := make([]custody.Descriptor, count)
	for index, name := range names {
		descriptors[index] = custody.Descriptor{Name: name, Number: FirstDescriptor + index}
	}
	if err := custody.Validate(descriptors); err != nil {
		return nil, false, errors.Join(ErrInvalidEnvironment, err)
	}
	return descriptors, true, nil
}

func closeSourceDescriptors(operations custody.Operations, descriptors []custody.Descriptor) error {
	set, err := custody.Adopt(operations, descriptors)
	if err != nil {
		return err
	}
	return set.Close()
}

func scrubEnvironment(environment Environment) error {
	var result error
	for _, key := range listenEnvironmentKeys {
		result = errors.Join(result, environment.Unsetenv(key))
	}
	return result
}
