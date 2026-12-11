//go:build linux

package custody

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// FR-SYSD-19, NFR-SYSD-06
func TestSystemOperationsDuplicatesWithCloseOnExec(t *testing.T) {
	t.Parallel()

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := read.Close(); err != nil {
			t.Errorf("read.Close() = %v", err)
		}
	})
	t.Cleanup(func() {
		if err := write.Close(); err != nil {
			t.Errorf("write.Close() = %v", err)
		}
	})

	operations, err := SystemOperations()
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := operations.DuplicateCloexec(int(read.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := operations.Close(duplicate); err != nil {
			t.Errorf("operations.Close(duplicate) = %v", err)
		}
	})

	flags, err := unix.FcntlInt(uintptr(duplicate), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("duplicated descriptor flags = %#x, want FD_CLOEXEC", flags)
	}
}
