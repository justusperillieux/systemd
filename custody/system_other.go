//go:build !linux

package custody

import systemd "github.com/justusperillieux/systemd"

// SystemOperations reports that native descriptor custody is unavailable.
// Injected Operations remain portable on every platform.
func SystemOperations() (Operations, error) {
	return nil, systemd.ErrUnsupportedPlatform
}
