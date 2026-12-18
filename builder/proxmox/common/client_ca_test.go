// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientPrivateCA(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"data":{"version":"9.2.1","release":"9.2","repoid":"abc"}}`)
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := Config{proxmoxURL: endpoint, Username: "example@pve!test", Token: "test"}
	get := func() error {
		api, err := newProxmoxClient(c)
		if err != nil {
			return err
		}
		var data map[string]any
		return api.GetJsonRetryable("/version", &data, 1, "x509")
	}
	if get() == nil {
		t.Fatal("server must be untrusted by default")
	}
	c.TLSCAFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(c.TLSCAFile, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := newProxmoxClient(c); err == nil {
		t.Fatal("malformed trust bundle accepted")
	}
	cert := &pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}
	if err := os.WriteFile(c.TLSCAFile, pem.EncodeToMemory(cert), 0600); err != nil {
		t.Fatal(err)
	}
	if err := get(); err != nil {
		t.Fatal(err)
	}
	c.TLSCAFile = ""
	if get() == nil {
		t.Fatal("client changed process-wide trust")
	}
}

func TestConflictingTLSSettings(t *testing.T) {
	raw := mandatoryConfig(t)
	raw["tls_ca_file"] = "example.pem"
	raw["insecure_skip_tls_verify"] = true
	var c Config
	if _, _, err := c.Prepare(&c, raw); err == nil || !strings.Contains(err.Error(), "tls_ca_file") {
		t.Fatalf("expected mutually exclusive TLS settings, got %v", err)
	}
}
