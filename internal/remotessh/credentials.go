package remotessh

import "botsteam/internal/credentialhost"

// Call only with a host key already verified by the application's trust store.
func CredentialScope(p Profile, fingerprint, kind, identity string) credentialhost.Scope {
	if kind != "ssh-key-passphrase" {
		identity = ""
	}
	return credentialhost.Scope{Host: p.Hostname, Port: p.Port, User: p.User, HostKey: fingerprint, Kind: kind, Identity: identity}
}
