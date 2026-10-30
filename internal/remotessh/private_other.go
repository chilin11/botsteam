//go:build !linux && !darwin && !windows

package remotessh

func checkPrivate(string, bool) error         { return ErrUnsupported }
func syncDirectory(string) error              { return ErrUnsupported }
func publishPrivateFile(string, string) error { return ErrUnsupported }
func EnsurePrivateDirectory(string) error     { return ErrUnsupported }
