package upstream

import "net/http"

// HTTPClientFor returns an HTTP client that sends creds to the upstream
// the way an HTTP upstream does (bearer token, refresh-and-retry once).
func HTTPClientFor(creds CredentialSource) *http.Client {
	return (&HTTP{Credentials: creds}).httpClient()
}
