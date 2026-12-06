//go:build !darwin && !linux && !windows

package codequerydeps

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func safeOwner(os.FileInfo) bool               { return false }
func windowsSystem() string                    { return "" }
func tryLock(*os.File) (bool, error)           { return false, errors.New("unsupported host") }
func runTree(context.Context, *exec.Cmd) error { return errors.New("unsupported host") }
