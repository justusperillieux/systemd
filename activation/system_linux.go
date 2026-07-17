//go:build linux

package activation

import (
	"os"

	"github.com/justusschock/go-systemd/custody"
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
	return FromEnvironment(systemEnvironment{}, os.Getpid(), operations)
}
