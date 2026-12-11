//go:build !linux

package notify

import (
	"errors"
	"testing"

	systemd "github.com/justusperillieux/systemd"
)

// FR-SYSD-14, NFR-SYSD-05
func TestNewSystemReportsUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	if _, err := NewSystem(); !errors.Is(err, systemd.ErrUnsupportedPlatform) {
		t.Fatalf("NewSystem() = %v, want ErrUnsupportedPlatform", err)
	}
}
