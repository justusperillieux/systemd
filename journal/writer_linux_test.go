//go:build linux

package journal

import (
	"bytes"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FR-SYSD-18, NFR-SYSD-01
func TestNativeWriterSendsExactMaximumDatagram(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "journal.sock")
	server, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socketPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("server.Close() = %v", err)
		}
	})

	writer, err := newAtPath(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Errorf("writer.Close() = %v", err)
		}
	})

	value := make([]byte, MaxFieldValueBytes)
	value[0] = '\n'
	name := strings.Repeat("A", MaxFieldNameBytes)
	if err := writer.Send(Field{Name: name, Value: value}); err != nil {
		t.Fatalf("Send(maximum field) = %v", err)
	}
	if err := server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, MaxEntryBytes+1)
	read, _, err := server.ReadFromUnix(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if read != MaxEntryBytes {
		t.Fatalf("received datagram size = %d, want %d", read, MaxEntryBytes)
	}
	if !bytes.Equal(buffer[:MaxFieldNameBytes], []byte(name)) {
		t.Fatal("maximum datagram did not preserve its field name")
	}
}
