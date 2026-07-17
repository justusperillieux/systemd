//go:build !linux

package journal

import (
	"errors"
	"testing"

	systemd "github.com/justusschock/go-systemd"
)

func TestNewReportsUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	if _, err := New(); !errors.Is(err, systemd.ErrUnsupportedPlatform) {
		t.Fatalf("New() = %v, want ErrUnsupportedPlatform", err)
	}
}
