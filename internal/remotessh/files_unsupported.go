//go:build !linux && !darwin

package remotessh

import (
	"fmt"
	"os"
)

type nativeRoot struct{}

func openNativeRoot(string) (nativeRoot, string, error) {
	return nativeRoot{}, "", fmt.Errorf("%w: native_nofollow_identity_atomic_CAS_not_validated", ErrUnsupported)
}
func (*nativeRoot) close() error                           { return nil }
func (*nativeRoot) read(string) (*os.File, error)          { return nil, ErrUnsupported }
func (*nativeRoot) list(string, bool) ([]FileEntry, error) { return nil, ErrUnsupported }
func (*nativeRoot) replace(string, []byte, string) error   { return ErrUnsupported }
func (*nativeRoot) upload(UploadChunk) error               { return ErrUnsupported }
func fileIdentity(st os.FileInfo) string {
	return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
}
func (*nativeRoot) openRead(string, bool) (*os.File, error) { return nil, ErrUnsupported }

func (*nativeRoot) checkCredentialPath(string, bool) error { return ErrUnsupported }
func (*nativeRoot) stamp(string, bool) (string, error)     { return "", ErrUnsupported }
