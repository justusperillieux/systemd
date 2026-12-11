//go:build linux

package notify

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FR-SYSD-14, NFR-SYSD-05
func TestNewSystemSendsARealUnixDatagram(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "notify.sock")
	server, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socketPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("server.Close() = %v", err)
		}
	})
	t.Setenv("NOTIFY_SOCKET", socketPath)

	client, err := NewSystem()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close() = %v", err)
		}
	})
	if _, exists := os.LookupEnv("NOTIFY_SOCKET"); exists {
		t.Fatal("NewSystem() did not scrub NOTIFY_SOCKET")
	}
	if err := client.Ready(); err != nil {
		t.Fatal(err)
	}
	if err := server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 64)
	read, _, err := server.ReadFromUnix(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(buffer[:read]), "READY=1"; got != want {
		t.Fatalf("datagram = %q, want %q", got, want)
	}
}
