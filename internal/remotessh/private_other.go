//go:build !linux && !darwin && !windows

package remotessh

import "os"

func checkPrivate(string, bool) error            { return ErrUnsupported }
func syncDirectory(string) error                 { return ErrUnsupported }
func publishPrivateFile(string, string) error    { return ErrUnsupported }
func EnsurePrivateDirectory(string) error        { return ErrUnsupported }
func createPrivateFile(string) (*os.File, error) { return nil, ErrUnsupported }
