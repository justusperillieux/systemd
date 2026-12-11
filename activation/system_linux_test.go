//go:build linux

package activation

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

const activationHelperEnvironment = "GO_SYSTEMD_ACTIVATION_HELPER"

// FR-SYSD-21
func TestFromSystemConsumesInheritedDescriptor(t *testing.T) {
	runActivationHelper(t, "success", 1)
}

// FR-SYSD-21
func TestFromSystemCleansAcceptedSourcesAfterTransferFailure(t *testing.T) {
	runActivationHelper(t, "transfer-failure", 2)
}

// FR-SYSD-21
func TestFromSystemDoesNotCloseSourcesBeforeValidation(t *testing.T) {
	for _, mode := range []string{"mismatched", "malformed"} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			runActivationHelper(t, mode, 1)
		})
	}
}

func runActivationHelper(t *testing.T, mode string, descriptorCount int) {
	t.Helper()
	extraFiles := make([]*os.File, 0, descriptorCount)
	for range descriptorCount {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = read.Close() })
		t.Cleanup(func() { _ = write.Close() })
		extraFiles = append(extraFiles, read)
	}

	command := exec.Command(os.Args[0], "-test.run=^TestActivationSystemHelper$")
	command.ExtraFiles = extraFiles
	command.Env = append(os.Environ(), activationHelperEnvironment+"="+mode)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("activation helper: %v\n%s", err, output)
	}
}

func TestActivationSystemHelper(t *testing.T) {
	mode := os.Getenv(activationHelperEnvironment)
	if mode == "" {
		t.Skip("subprocess helper")
	}
	if mode != "success" && mode != "transfer-failure" && mode != "mismatched" && mode != "malformed" {
		t.Fatalf("unknown helper mode %q", mode)
	}

	processID := os.Getpid()
	if mode == "mismatched" {
		processID++
	}
	if err := os.Setenv("LISTEN_PID", strconv.Itoa(processID)); err != nil {
		t.Fatal(err)
	}
	descriptorCount := "1"
	if mode == "transfer-failure" {
		descriptorCount = "2"
	}
	if mode == "malformed" {
		descriptorCount = "not-a-count"
	}
	if err := os.Setenv("LISTEN_FDS", descriptorCount); err != nil {
		t.Fatal(err)
	}
	names := "api"
	if mode == "transfer-failure" {
		names = "api:metrics"
	}
	if err := os.Setenv("LISTEN_FDNAMES", names); err != nil {
		t.Fatal(err)
	}
	identity := currentProcessIdentity()
	if mode == "success" && identity.PIDFDID != nil {
		if err := os.Setenv("LISTEN_PIDFDID", strconv.FormatUint(*identity.PIDFDID, 10)); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Unsetenv("LISTEN_PIDFDID"); err != nil {
		t.Fatal(err)
	}

	if mode == "transfer-failure" {
		if err := unix.Close(FirstDescriptor + 1); err != nil {
			t.Fatal(err)
		}
	}

	listeners, receiveErr := FromSystem()
	if mode == "transfer-failure" || mode == "malformed" {
		if receiveErr == nil {
			t.Fatal("FromSystem() = nil error, want failure")
		}
		if listeners != nil {
			t.Fatal("FromSystem() returned listeners after failure")
		}
		wantSourceClosed := mode == "transfer-failure"
		_, descriptorErr := unix.FcntlInt(FirstDescriptor, unix.F_GETFD, 0)
		if wantSourceClosed && !errors.Is(descriptorErr, unix.EBADF) {
			t.Fatalf("accepted source descriptor remains open: %v", descriptorErr)
		}
		if !wantSourceClosed && descriptorErr != nil {
			t.Fatalf("pre-validation failure closed source descriptor: %v", descriptorErr)
		}
		return
	}
	if receiveErr != nil {
		t.Fatal(receiveErr)
	}
	if mode == "mismatched" {
		if listeners.Len() != 0 {
			t.Fatalf("Len() = %d, want 0", listeners.Len())
		}
		if _, err := unix.FcntlInt(FirstDescriptor, unix.F_GETFD, 0); err != nil {
			t.Fatalf("PID mismatch closed source descriptor: %v", err)
		}
		if err := listeners.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	if listeners.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", listeners.Len())
	}
	descriptor := listeners.Descriptors()[0]
	if descriptor.Number == FirstDescriptor {
		t.Fatalf("returned descriptor = %d, want a distinct duplicate", descriptor.Number)
	}
	flags, err := unix.FcntlInt(uintptr(descriptor.Number), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("returned descriptor flags = %#x, want FD_CLOEXEC", flags)
	}
	if _, err := unix.FcntlInt(FirstDescriptor, unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		t.Fatalf("source descriptor remains open: %v", err)
	}
	for _, key := range listenEnvironmentKeys {
		if value, exists := os.LookupEnv(key); exists {
			t.Fatalf("%s remains set to %s", key, fmt.Sprintf("%q", value))
		}
	}
	if err := listeners.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(uintptr(descriptor.Number), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		t.Fatalf("returned descriptor remains open after Close: %v", err)
	}
}
