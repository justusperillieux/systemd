//go:build linux

package notify

import (
	"net"
	"os"
)

type systemEnvironment struct{}

func (systemEnvironment) LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }
func (systemEnvironment) Unsetenv(key string) error           { return os.Unsetenv(key) }

type systemDialer struct{}

func (systemDialer) DialUnixgram(address string) (Datagram, error) {
	return net.DialUnix("unixgram", nil, &net.UnixAddr{Name: address, Net: "unixgram"})
}

// NewSystem constructs a client from the current process environment and the
// native Linux Unix datagram transport.
func NewSystem() (*Client, error) {
	return NewWithMonotonicClock(systemDialer{}, systemEnvironment{}, SystemClock{})
}
