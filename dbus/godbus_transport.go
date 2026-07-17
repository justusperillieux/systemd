package dbus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	godbus "github.com/godbus/dbus/v5"
)

const systemdDestination = "org.freedesktop.systemd1"

type godConnection interface {
	call(context.Context, ObjectPath, string, ...any) *godbus.Call
	addMatchSignal(...godbus.MatchOption) error
	removeMatchSignal(...godbus.MatchOption) error
	signal(chan<- *godbus.Signal)
	removeSignal(chan<- *godbus.Signal)
	close() error
}

type godBus struct {
	connection godConnection
}

func newGodBus(connection godConnection) *godBus {
	return &godBus{connection: connection}
}

func (bus *godBus) Call(ctx context.Context, call MethodCall) ([]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !godbus.ObjectPath(call.Path).IsValid() || call.Interface == "" || call.Member == "" {
		return nil, fmt.Errorf("%w: invalid method call", ErrMalformedReply)
	}
	arguments, err := wireArguments(call.Arguments)
	if err != nil {
		return nil, err
	}
	reply := bus.connection.call(ctx, call.Path, call.Interface+"."+call.Member, arguments...)
	if reply == nil {
		return nil, ErrMalformedReply
	}
	if reply.Err != nil {
		return nil, wrapDBusError(reply.Err)
	}
	return unwrapValues(reply.Body)
}

func (bus *godBus) Subscribe(match SignalMatch) (Subscription, <-chan Signal, error) {
	if !godbus.ObjectPath(match.Path).IsValid() || match.Interface == "" || match.Member == "" {
		return nil, nil, fmt.Errorf("%w: invalid signal match", ErrMalformedReply)
	}
	options := []godbus.MatchOption{
		godbus.WithMatchSender(systemdDestination),
		godbus.WithMatchObjectPath(godbus.ObjectPath(match.Path)),
		godbus.WithMatchInterface(match.Interface),
		godbus.WithMatchMember(match.Member),
	}
	raw := make(chan *godbus.Signal, 64)
	bus.connection.signal(raw)
	if err := bus.connection.addMatchSignal(options...); err != nil {
		bus.connection.removeSignal(raw)
		return nil, nil, err
	}
	subscription := &godSubscription{
		connection: bus.connection,
		options:    options,
		raw:        raw,
		out:        make(chan Signal, 64),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	go subscription.dispatch()
	return subscription, subscription.out, nil
}

func (bus *godBus) Close() error {
	return bus.connection.close()
}

type godSubscription struct {
	connection godConnection
	options    []godbus.MatchOption
	raw        chan *godbus.Signal
	out        chan Signal
	stop       chan struct{}
	done       chan struct{}
	once       sync.Once
	closeErr   error
}

func (subscription *godSubscription) Close() error {
	subscription.once.Do(func() {
		subscription.closeErr = subscription.connection.removeMatchSignal(subscription.options...)
		subscription.connection.removeSignal(subscription.raw)
		close(subscription.stop)
		<-subscription.done
	})
	return subscription.closeErr
}

func (subscription *godSubscription) dispatch() {
	defer close(subscription.done)
	defer close(subscription.out)
	for {
		select {
		case <-subscription.stop:
			return
		case raw, open := <-subscription.raw:
			if !open {
				return
			}
			signal, err := convertSignal(raw)
			if err != nil {
				continue
			}
			select {
			case subscription.out <- signal:
			case <-subscription.stop:
				return
			}
		}
	}
}

func convertSignal(signal *godbus.Signal) (Signal, error) {
	if signal == nil || !signal.Path.IsValid() {
		return Signal{}, ErrMalformedReply
	}
	separator := strings.LastIndexByte(signal.Name, '.')
	if separator <= 0 || separator == len(signal.Name)-1 {
		return Signal{}, ErrMalformedReply
	}
	body, err := unwrapValues(signal.Body)
	if err != nil {
		return Signal{}, err
	}
	return Signal{
		Path:      ObjectPath(signal.Path),
		Interface: signal.Name[:separator],
		Member:    signal.Name[separator+1:],
		Body:      body,
	}, nil
}

func wrapDBusError(err error) error {
	var value godbus.Error
	if errors.As(err, &value) {
		return newNamedDBusError(value.Name, err)
	}
	var pointer *godbus.Error
	if errors.As(err, &pointer) && pointer != nil {
		return newNamedDBusError(pointer.Name, err)
	}
	return err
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
