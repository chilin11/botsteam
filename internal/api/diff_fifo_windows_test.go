//go:build windows

package api

import "errors"

func makeFifoForTest(path string) error {
	return errors.New("mkfifo not supported on windows")
}
