// Copyright IBM Corp. 2019, 2025
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"net"
	"testing"

	"github.com/Telmate/proxmox-api-go/proxmox"
	"github.com/stretchr/testify/assert"
)

func TestAgentStateError(t *testing.T) {
	assert.NoError(t, agentStateError(proxmox.GuestAgentStateRunning))
	assert.EqualError(t, agentStateError(proxmox.GuestAgentStateNotRunning), "guest agent is not running")
	assert.EqualError(t, agentStateError(proxmox.GuestAgentStateVmNotRunning), "VM is not running")
	assert.Error(t, agentStateError(proxmox.GuestAgentStateUnknown))
}

func TestPickIP(t *testing.T) {
	ips := func(s ...string) []net.IP {
		var r []net.IP
		for _, a := range s {
			r = append(r, net.ParseIP(a))
		}
		return r
	}
	assert.Equal(t, "10.0.0.5", pickIP(ips("127.0.0.1", "fe80::1", "2001:db8::5", "10.0.0.5")).String(), "IPv4 wins on dual stack")
	assert.Equal(t, "2001:db8::5", pickIP(ips("::1", "fe80::1", "2001:db8::5")).String(), "IPv6 only")
	assert.Equal(t, "fd00::5", pickIP(ips("fe80::1", "fd00::5")).String(), "unique local counts")
	assert.Nil(t, pickIP(ips("127.0.0.1", "::1", "fe80::1", "ff02::1", "0.0.0.0")))
}
