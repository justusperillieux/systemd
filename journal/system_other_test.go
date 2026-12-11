//go:build !linux

package journal

import (
	"errors"
	"testing"

	systemd "github.com/justusperillieux/systemd"
)

// FR-SYSD-18, NFR-SYSD-01
func TestNewReportsUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	if _, err := New(); !errors.Is(err, systemd.ErrUnsupportedPlatform) {
		t.Fatalf("New() = %v, want ErrUnsupportedPlatform", err)
	}
}
