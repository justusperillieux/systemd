//go:build linux

package journal

import "net"

// New connects to the host journald native datagram socket. The returned
// Writer owns the connection.
func New() (*Writer, error) {
	connection, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: SocketPath, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	writer, err := NewWriter(connection)
	if err != nil {
		_ = connection.Close()
		return nil, err
	}
	return writer, nil
}
