//go:build linux

package dbus

import (
	"context"

	godbus "github.com/godbus/dbus/v5"
)

// ConnectSystemBus opens the host system bus using godbus. The caller owns the
// returned transport.
func ConnectSystemBus() (Bus, error) {
	connection, err := godbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return newGodBus(&liveGodConnection{connection: connection}), nil
}

type liveGodConnection struct {
	connection *godbus.Conn
}

func (connection *liveGodConnection) call(
	ctx context.Context,
	path ObjectPath,
	method string,
	arguments ...any,
) *godbus.Call {
	object := connection.connection.Object(systemdDestination, godbus.ObjectPath(path))
	return object.CallWithContext(ctx, method, 0, arguments...)
}

func (connection *liveGodConnection) addMatchSignal(options ...godbus.MatchOption) error {
	return connection.connection.AddMatchSignal(options...)
}

func (connection *liveGodConnection) removeMatchSignal(options ...godbus.MatchOption) error {
	return connection.connection.RemoveMatchSignal(options...)
}

func (connection *liveGodConnection) signal(channel chan<- *godbus.Signal) {
	connection.connection.Signal(channel)
}

func (connection *liveGodConnection) removeSignal(channel chan<- *godbus.Signal) {
	connection.connection.RemoveSignal(channel)
}

func (connection *liveGodConnection) close() error {
	return connection.connection.Close()
}
