package safefile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// CreatePrivateNamedDir creates a new private leaf and never reuses an existing one.
func CreatePrivateNamedDir(path string) error { return makePrivateDir(path) }

// EnsurePrivateDir creates one private directory or validates an existing leaf.
// The caller owns and creates the parent; this never repairs an existing ACL.
func EnsurePrivateDir(path string) error {
	if err := makePrivateDir(path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return CheckPrivateDir(path)
}

func CreatePrivateDir(parent, prefix string) (string, error) {
	for range 10 {
		var suffix [12]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", err
		}
		name := filepath.Join(parent, prefix+hex.EncodeToString(suffix[:]))
		if err := makePrivateDir(name); !errors.Is(err, os.ErrExist) {
			if err != nil {
				return "", err
			}
			return name, nil
		}
	}
	return "", os.ErrExist
}

// CreatePrivateFile exclusively initializes a private file (no overwrite).
func CreatePrivateFile(path string, raw []byte) error {
	f, err := openPrivateFile(path)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(path)
	}
	return err
}

// WritePrivate replaces a private file after writing and closing an exclusive
// sibling with platform-specific access controls. It never mutates a target ACL.
func WritePrivate(path string, raw []byte) error {
	f, err := CreatePrivateTemp(filepath.Dir(path), ".private-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
