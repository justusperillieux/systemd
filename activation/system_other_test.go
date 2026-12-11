//go:build !linux

package activation

import (
	"errors"
	"testing"

	systemd "github.com/justusperillieux/systemd"
)

// FR-SYSD-21
func TestFromSystemReportsUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	if _, err := FromSystem(); !errors.Is(err, systemd.ErrUnsupportedPlatform) {
		t.Fatalf("FromSystem() = %v, want ErrUnsupportedPlatform", err)
	}
}
