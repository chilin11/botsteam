package remotessh

import (
	"errors"

	"golang.org/x/crypto/ssh"
)

// Only encrypted keys need a vault lookup. In particular, an old saved
// passphrase must not prevent an unencrypted identity from being parsed.
func privateKeySigner(data []byte, passphrase func() (string, error)) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(data)
	if err == nil {
		return signer, nil
	}
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) {
		return nil, errors.New("private key format is invalid; select a valid SSH private key")
	}
	pass, err := passphrase()
	if err != nil {
		return nil, err
	}
	if pass == "" {
		return nil, errors.New("encrypted private key passphrase is missing; unlock saved credentials or enter the key passphrase")
	}
	signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(pass))
	if err != nil {
		return nil, errors.New("private key passphrase rejected; enter the key passphrase again")
	}
	return signer, nil
}
