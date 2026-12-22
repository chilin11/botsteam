package main

import (
	"errors"
	"os"
	"path/filepath"

	"botsteam/internal/piruntime"
)

const controlExtensionEntry = "control-entry.ts"

// Install the trusted embedded bundle, publishing its entry after the modules.
// Replacement uses temp regular files, not writes through an old symlink.
func installControlExtension(dataDir string) (string, error) {
	for _, name := range append(piruntime.ControlExtensionModules(), controlExtensionEntry) {
		raw, err := controlExtension.ReadFile("resources/extensions/" + name)
		if err != nil {
			return "", err
		}
		if err = installPrivateExtensionFile(dataDir, name, raw); err != nil {
			return "", err
		}
	}
	return filepath.Join(dataDir, controlExtensionEntry), nil
}

func installPrivateExtensionFile(dir, name string, raw []byte) error {
	f, err := os.CreateTemp(dir, ".control-resource-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
