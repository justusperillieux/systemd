// Package notify sends service state and watchdog datagrams using systemd's
// notification protocol.
package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	notifySocketEnvironment = "NOTIFY_SOCKET"
	watchdogUsecEnvironment = "WATCHDOG_USEC"
	watchdogPIDEnvironment  = "WATCHDOG_PID"
)

var (
	// ErrInvalidClient reports a missing injected dependency.
	ErrInvalidClient = errors.New("systemd notify: invalid client dependency")
	// ErrInvalidSocket reports an unsupported NOTIFY_SOCKET address.
	ErrInvalidSocket = errors.New("systemd notify: invalid socket address")
	// ErrInvalidState reports unsafe or malformed state data.
	ErrInvalidState = errors.New("systemd notify: invalid state")
	// ErrInvalidWatchdog reports malformed watchdog environment configuration.
	ErrInvalidWatchdog = errors.New("systemd notify: invalid watchdog configuration")
)

// Environment is the environment access required by notification and
// watchdog setup.
type Environment interface {
	LookupEnv(key string) (string, bool)
	Unsetenv(key string) error
}

// Datagram is one connected Unix datagram transport. Close must be safe to
// call concurrently with Write and must interrupt a blocked Write.
type Datagram interface {
	io.Writer
	io.Closer
}

// Dialer opens a connected Unix datagram transport. Abstract addresses are
// passed with a leading NUL byte.
type Dialer interface {
	DialUnixgram(address string) (Datagram, error)
}

// Ticker is the narrow periodic timer used by RunWatchdog.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

// Clock creates watchdog tickers.
type Clock interface {
	NewTicker(interval time.Duration) Ticker
}

// MonotonicClock reports microseconds from the operating system's monotonic
// clock for the systemd notify-reload protocol.
type MonotonicClock interface {
	MonotonicMicroseconds() (uint64, error)
}

// SystemClock creates real wall-clock tickers.
type SystemClock struct{}

// NewTicker implements Clock.
func (SystemClock) NewTicker(interval time.Duration) Ticker {
	return realTicker{Ticker: time.NewTicker(interval)}
}

type realTicker struct {
	*time.Ticker
}

func (ticker realTicker) C() <-chan time.Time { return ticker.Ticker.C }

// Client owns an optional connected notification socket. A Client must not be
// copied after first use.
type Client struct {
	mu             sync.Mutex
	writeMu        sync.Mutex
	datagram       Datagram
	environment    Environment
	monotonicClock MonotonicClock
	enabled        bool
	closed         bool
}

// New reads and always scrubs NOTIFY_SOCKET, then connects through dialer. A
// missing NOTIFY_SOCKET returns a disabled client whose notification methods
// are no-ops.
func New(dialer Dialer, environment Environment) (*Client, error) {
	return NewWithMonotonicClock(dialer, environment, SystemClock{})
}

// NewWithMonotonicClock behaves like New and injects the monotonic clock used
// by Reloading.
func NewWithMonotonicClock(dialer Dialer, environment Environment, monotonicClock MonotonicClock) (*Client, error) {
	if dialer == nil || environment == nil || monotonicClock == nil {
		return nil, ErrInvalidClient
	}
	address, exists := environment.LookupEnv(notifySocketEnvironment)
	if !exists {
		if err := environment.Unsetenv(notifySocketEnvironment); err != nil {
			return nil, err
		}
		return &Client{environment: environment, monotonicClock: monotonicClock}, nil
	}

	normalized, addressErr := normalizeSocketAddress(address)
	if addressErr != nil {
		return nil, errors.Join(addressErr, environment.Unsetenv(notifySocketEnvironment))
	}
	datagram, dialErr := dialer.DialUnixgram(normalized)
	unsetErr := environment.Unsetenv(notifySocketEnvironment)
	if dialErr != nil {
		return nil, errors.Join(dialErr, unsetErr)
	}
	if datagram == nil {
		return nil, errors.Join(ErrInvalidClient, unsetErr)
	}
	if unsetErr != nil {
		return nil, errors.Join(unsetErr, datagram.Close())
	}
	return &Client{
		datagram:       datagram,
		environment:    environment,
		monotonicClock: monotonicClock,
		enabled:        true,
	}, nil
}

// Enabled reports whether the client has a notification socket.
func (client *Client) Enabled() bool {
	if client == nil {
		return false
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.enabled && !client.closed
}

// Ready reports successful startup or reload completion.
func (client *Client) Ready() error { return client.send("READY=1") }

// Status reports a single-line UTF-8 service status.
func (client *Client) Status(status string) error {
	if !utf8.ValidString(status) || strings.ContainsAny(status, "\x00\r\n") {
		return fmt.Errorf("%w: status must be single-line UTF-8", ErrInvalidState)
	}
	return client.send("STATUS=" + status)
}

// MainPID changes the service's main process identifier.
func (client *Client) MainPID(processID int) error {
	if processID <= 0 || int64(processID) > math.MaxInt32 {
		return fmt.Errorf("%w: PID must be positive pid_t", ErrInvalidState)
	}
	return client.send("MAINPID=" + strconv.Itoa(processID))
}

// Watchdog sends one keep-alive ping.
func (client *Client) Watchdog() error { return client.send("WATCHDOG=1") }

// Reloading reports that configuration reload has begun.
func (client *Client) Reloading() error {
	return client.sendDynamic(func() (string, error) {
		microseconds, err := client.monotonicClock.MonotonicMicroseconds()
		if err != nil {
			return "", err
		}
		return "RELOADING=1\nMONOTONIC_USEC=" + strconv.FormatUint(microseconds, 10), nil
	})
}

// Stopping reports that service shutdown has begun.
func (client *Client) Stopping() error { return client.send("STOPPING=1") }

// RunWatchdog reads and always scrubs WATCHDOG_USEC and WATCHDOG_PID. When
// enabled for the current process, it pings at half the configured interval
// until cancellation or a send failure. Cancellation closes the Client so a
// blocked transport write is interrupted.
func (client *Client) RunWatchdog(ctx context.Context, clock Clock) error {
	if client == nil || client.environment == nil || ctx == nil || clock == nil {
		return ErrInvalidClient
	}
	interval, enabled, err := watchdogInterval(client.environment)
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ticker := clock.NewTicker(interval / 2)
	if ticker == nil {
		return ErrInvalidClient
	}
	defer ticker.Stop()
	closeComplete := make(chan struct{})
	stopClose := context.AfterFunc(ctx, func() {
		_ = client.Close()
		close(closeComplete)
	})
	defer func() {
		if !stopClose() {
			<-closeComplete
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C():
			if err := client.Watchdog(); err != nil {
				if contextErr := ctx.Err(); contextErr != nil {
					return contextErr
				}
				return err
			}
		}
	}
}

// Close closes the notification socket once.
func (client *Client) Close() error {
	if client == nil {
		return nil
	}
	client.mu.Lock()
	if client.closed {
		client.mu.Unlock()
		return nil
	}
	client.closed = true
	client.enabled = false
	datagram := client.datagram
	client.mu.Unlock()
	if datagram == nil {
		return nil
	}
	return datagram.Close()
}

func (client *Client) send(state string) error {
	return client.sendDynamic(func() (string, error) { return state, nil })
}

func (client *Client) sendDynamic(state func() (string, error)) error {
	if client == nil {
		return io.ErrClosedPipe
	}
	client.writeMu.Lock()
	defer client.writeMu.Unlock()
	client.mu.Lock()
	if client.closed {
		client.mu.Unlock()
		return io.ErrClosedPipe
	}
	if !client.enabled {
		client.mu.Unlock()
		return nil
	}
	datagram := client.datagram
	client.mu.Unlock()
	payload, err := state()
	if err != nil {
		return err
	}
	written, err := datagram.Write([]byte(payload))
	if written != len(payload) {
		return errors.Join(err, io.ErrShortWrite)
	}
	return err
}

func normalizeSocketAddress(address string) (string, error) {
	if address == "" || strings.ContainsAny(address, "\x00\r\n") {
		return "", ErrInvalidSocket
	}
	switch address[0] {
	case '/':
		return address, nil
	case '@':
		if len(address) == 1 {
			return "", ErrInvalidSocket
		}
		return "\x00" + address[1:], nil
	default:
		return "", ErrInvalidSocket
	}
}

func watchdogInterval(environment Environment) (time.Duration, bool, error) {
	usec, usecExists := environment.LookupEnv(watchdogUsecEnvironment)
	processID, processIDExists := environment.LookupEnv(watchdogPIDEnvironment)
	unsetErr := errors.Join(
		environment.Unsetenv(watchdogUsecEnvironment),
		environment.Unsetenv(watchdogPIDEnvironment),
	)
	if !usecExists {
		return 0, false, unsetErr
	}

	microseconds, parseErr := strconv.ParseUint(usec, 10, 64)
	if parseErr != nil || microseconds == 0 || microseconds > uint64(math.MaxInt64/int64(time.Microsecond)) {
		return 0, false, errors.Join(ErrInvalidWatchdog, parseErr, unsetErr)
	}
	if processIDExists {
		parsedPID, err := strconv.ParseInt(processID, 10, 32)
		if err != nil || parsedPID <= 0 {
			return 0, false, errors.Join(ErrInvalidWatchdog, err, unsetErr)
		}
		if int(parsedPID) != os.Getpid() {
			return 0, false, unsetErr
		}
	}
	return time.Duration(microseconds) * time.Microsecond, true, unsetErr
}
