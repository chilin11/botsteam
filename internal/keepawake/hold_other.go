//go:build !darwin

package keepawake

import "errors"

// System is available on macOS only.
func System() (func(), error) { return nil, errors.ErrUnsupported }

// Supported reports whether System works on this platform.
const Supported = false
