//go:build !linux

package lab

import (
	"errors"
	"os"
)

// cloneFile is only implemented on Linux; elsewhere files are copied.
func cloneFile(_, _ *os.File) error { return errors.ErrUnsupported }
