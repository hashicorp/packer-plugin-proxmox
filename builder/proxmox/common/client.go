// Copyright IBM Corp. 2019, 2026
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/Telmate/proxmox-api-go/proxmox"
)

func newProxmoxClient(config Config) (*proxmox.Client, error) {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: config.SkipCertValidation,
	}

	// Create an HTTP client that respects standard proxy environment variables
	// (HTTPS_PROXY, HTTP_PROXY, NO_PROXY). The upstream Telmate library sets
	// Proxy: nil when no explicit proxy string is provided, which disables
	// proxy support entirely. By passing our own http.Client, we ensure
	// proxy env vars are honored.
	httpClient := &http.Client{
		Transport: tlsHintTransport{base: &http.Transport{
			TLSClientConfig:    tlsConfig,
			DisableCompression: true,
			Proxy:              http.ProxyFromEnvironment,
		}},
	}

	client, err := proxmox.NewClient(strings.TrimSuffix(config.proxmoxURL.String(), "/"), httpClient, "", tlsConfig, "", int(config.TaskTimeout.Seconds()))
	if err != nil {
		return nil, wrapTLSError(err)
	}

	*proxmox.Debug = config.PackerDebug

	if config.Token != "" {
		// configure token auth
		log.Print("using token auth")
		client.SetAPIToken(config.Username, config.Token)
	} else {
		// fallback to login if not using tokens
		log.Print("using password auth")
		err = client.Login(config.Username, config.Password, "")
		if err != nil {
			return nil, wrapTLSError(err)
		}
	}

	return client, nil
}

// tlsHintTransport wraps an http.RoundTripper so that TLS certificate
// verification failures carry an actionable hint for every request made
// through the client, regardless of the authentication mode. Token
// authentication performs no request while the client is created, so the
// handshake error only appears on the first API call.
type tlsHintTransport struct {
	base http.RoundTripper
}

func (t tlsHintTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, wrapTLSError(err)
	}
	return resp, nil
}

// tlsHintError is an error that already carries the insecure_skip_tls_verify
// hint, so it is not wrapped a second time.
type tlsHintError struct {
	err error
}

func (e *tlsHintError) Error() string {
	return fmt.Sprintf(
		"TLS certificate verification failed connecting to Proxmox: %s\n\n"+
			"Hint: If your Proxmox server uses a self-signed certificate, add\n"+
			"  insecure_skip_tls_verify = true\n"+
			"to your builder configuration. Do NOT use this option in production.",
		e.err,
	)
}

func (e *tlsHintError) Unwrap() error { return e.err }

// wrapTLSError inspects err for known x509 certificate errors and, if found,
// wraps it with an actionable hint pointing to insecure_skip_tls_verify.
// All other errors are returned unchanged, and an error that already carries
// the hint is not wrapped again.
func wrapTLSError(err error) error {
	if err == nil {
		return nil
	}

	var hinted *tlsHintError
	if errors.As(err, &hinted) {
		return err
	}

	var unknownAuthority x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError

	if errors.As(err, &unknownAuthority) || errors.As(err, &hostnameErr) || errors.As(err, &certInvalid) {
		return &tlsHintError{err: err}
	}

	return err
}
