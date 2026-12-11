//go:build !linux

package custody

import (
	"errors"
	"testing"

	systemd "github.com/justusperillieux/systemd"
)

func TestSystemOperationsReportsUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	if _, err := SystemOperations(); !errors.Is(err, systemd.ErrUnsupportedPlatform) {
		t.Fatalf("SystemOperations() = %v, want ErrUnsupportedPlatform", err)
	}
}
