//go:build !linux

package activation

import (
	"errors"
	"testing"

	systemd "github.com/justusperillieux/systemd"
)

func TestFromSystemReportsUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	if _, err := FromSystem(); !errors.Is(err, systemd.ErrUnsupportedPlatform) {
		t.Fatalf("FromSystem() = %v, want ErrUnsupportedPlatform", err)
	}
}
