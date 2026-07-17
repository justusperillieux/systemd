//go:build linux

package custody

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSystemOperationsDuplicatesWithCloseOnExec(t *testing.T) {
	t.Parallel()

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()

	operations, err := SystemOperations()
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := operations.DuplicateCloexec(int(read.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer operations.Close(duplicate)

	flags, err := unix.FcntlInt(uintptr(duplicate), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("duplicated descriptor flags = %#x, want FD_CLOEXEC", flags)
	}
}
