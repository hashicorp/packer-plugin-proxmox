// Copyright IBM Corp. 2026
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Telmate/proxmox-api-go/proxmox"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/stretchr/testify/require"
)

func TestPowerActionSingleSubmission(t *testing.T) {
	for _, tc := range []struct {
		action  string
		reply   string
		wantErr bool
	}{
		{"start", "", true},
		{"shutdown", `{"data":null}`, true},
		{"stop", `{"data":"UPID:test:00000001:00000001:00000001:qmstop:100:root@pam:"}`, false},
	} {
		t.Run(tc.action, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					posts.Add(1)
					if r.URL.Path != "/nodes/test/qemu/100/status/"+tc.action {
						t.Errorf("unexpected request path %s", r.URL.Path)
					}
					if tc.reply == "" {
						http.Error(w, "task response lost", http.StatusBadGateway)
						return
					}
					_, _ = w.Write([]byte(tc.reply))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"status":"stopped","exitstatus":"OK"}}`))
			}))
			defer server.Close()
			u, err := url.Parse(server.URL)
			require.NoError(t, err)
			cfg := &Config{proxmoxURL: u, Username: "user@pve!test", Token: "example", TaskTimeout: time.Minute, DisablePowerRetries: true}
			client, err := newProxmoxClient(*cfg)
			require.NoError(t, err)
			ref := proxmox.NewVmRef(100)
			ref.SetNode("test")
			ref.SetVmType("qemu")
			state := new(multistep.BasicStateBag)
			state.Put("config", cfg)
			state.Put("proxmoxClient", client)
			_, err = powerAction(state, ref, tc.action, func(*proxmox.VmRef) (string, error) {
				t.Fatal("unexpected retrying code path")
				return "", nil
			})
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, int32(1), posts.Load())
		})
	}
}
