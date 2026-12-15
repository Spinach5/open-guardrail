//go:build !linux && !darwin

package localdaemon

import "errors"

func WithLock(_ string, _ func() error) error {
	return errors.New("local ScenarioPack integrations currently support macOS and Linux")
}
