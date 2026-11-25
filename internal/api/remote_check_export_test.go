package api

import "net/http"

// SetPublicCheckTransport lets external tests route the public-address check
// through a simulated tunnel / reverse proxy.
func SetPublicCheckTransport(rt http.RoundTripper) func() {
	old := publicCheckTransport
	publicCheckTransport = rt
	return func() { publicCheckTransport = old }
}
