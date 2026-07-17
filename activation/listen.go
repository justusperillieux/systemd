// Package activation receives, names, and takes independent custody of
// systemd socket-activation descriptors.
package activation

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/justusschock/go-systemd/custody"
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

var listenEnvironmentKeys = []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"}

// Environment is the environment access required for socket activation.
type Environment interface {
	LookupEnv(key string) (string, bool)
	Unsetenv(key string) error
}

// Listeners owns close-on-exec duplicates of socket-activation descriptors.
// The inherited source descriptors remain owned by the caller.
type Listeners struct {
	set *custody.Set
}

// FromEnvironment reads socket-activation variables for processID and always
// scrubs LISTEN_PID, LISTEN_FDS, and LISTEN_FDNAMES. Matching inherited
// descriptors are duplicated with close-on-exec before they are returned.
func FromEnvironment(environment Environment, processID int, operations custody.Operations) (*Listeners, error) {
	if environment == nil {
		return nil, ErrInvalidEnvironment
	}
	values := make(map[string]string, len(listenEnvironmentKeys))
	present := make(map[string]bool, len(listenEnvironmentKeys))
	for _, key := range listenEnvironmentKeys {
		values[key], present[key] = environment.LookupEnv(key)
	}

	set, parseErr := parseEnvironment(values, present, processID, operations)
	scrubErr := scrubEnvironment(environment)
	if parseErr != nil {
		return nil, errors.Join(parseErr, scrubErr)
	}
	if scrubErr != nil {
		return nil, errors.Join(scrubErr, set.Close())
	}
	return &Listeners{set: set}, nil
}

// Descriptors returns an independently owned descriptor snapshot.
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

func parseEnvironment(values map[string]string, present map[string]bool, processID int, operations custody.Operations) (*custody.Set, error) {
	if processID <= 0 || int64(processID) > math.MaxInt32 {
		return nil, ErrInvalidProcessID
	}
	if operations == nil {
		return nil, ErrInvalidOperations
	}
	if !present["LISTEN_PID"] {
		return custody.Duplicate(operations, nil)
	}
	listenPID, err := strconv.ParseInt(values["LISTEN_PID"], 10, 32)
	if err != nil || listenPID <= 0 {
		return nil, errors.Join(ErrInvalidEnvironment, err)
	}
	if int(listenPID) != processID {
		return custody.Duplicate(operations, nil)
	}

	if !present["LISTEN_FDS"] {
		if present["LISTEN_FDNAMES"] {
			return nil, fmt.Errorf("%w: LISTEN_FDNAMES without LISTEN_FDS", ErrInvalidEnvironment)
		}
		return custody.Duplicate(operations, nil)
	}
	count64, err := strconv.ParseInt(values["LISTEN_FDS"], 10, 32)
	if err != nil || count64 <= 0 || count64 > math.MaxInt32-FirstDescriptor {
		return nil, errors.Join(ErrInvalidEnvironment, err)
	}
	count := int(count64)

	names := make([]string, count)
	if present["LISTEN_FDNAMES"] {
		names = strings.Split(values["LISTEN_FDNAMES"], ":")
		if len(names) != count {
			return nil, fmt.Errorf("%w: descriptor-name count %d does not match descriptor count %d", ErrInvalidEnvironment, len(names), count)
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
	set, err := custody.Duplicate(operations, descriptors)
	if errors.Is(err, custody.ErrInvalidDescriptor) {
		return nil, errors.Join(ErrInvalidEnvironment, err)
	}
	return set, err
}

func scrubEnvironment(environment Environment) error {
	var result error
	for _, key := range listenEnvironmentKeys {
		result = errors.Join(result, environment.Unsetenv(key))
	}
	return result
}
