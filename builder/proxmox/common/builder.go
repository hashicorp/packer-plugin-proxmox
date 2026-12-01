// Copyright IBM Corp. 2019, 2025
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/Telmate/proxmox-api-go/proxmox"
	"github.com/hashicorp/packer-plugin-sdk/communicator"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/multistep/commonsteps"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

func NewSharedBuilder(id string, config Config, preSteps []multistep.Step, postSteps []multistep.Step, vmCreator ProxmoxVMCreator) *Builder {
	return &Builder{
		id:        id,
		config:    config,
		preSteps:  preSteps,
		postSteps: postSteps,
		vmCreator: vmCreator,
	}
}

type Builder struct {
	id            string
	config        Config
	preSteps      []multistep.Step
	postSteps     []multistep.Step
	runner        multistep.Runner
	proxmoxClient *proxmox.Client
	vmCreator     ProxmoxVMCreator
}

func (b *Builder) Run(ctx context.Context, ui packersdk.Ui, hook packersdk.Hook, state multistep.StateBag) (packersdk.Artifact, error) {
	var err error
	b.proxmoxClient, err = newProxmoxClient(ctx, b.config)
	if err != nil {
		return nil, err
	}

	// Set up the state
	state.Put("config", &b.config)
	state.Put("proxmoxClient", b.proxmoxClient)
	state.Put("hook", hook)
	state.Put("ui", ui)

	comm := &b.config.Comm

	// Build the steps
	coreSteps := []multistep.Step{
		&stepStartVM{
			vmCreator: b.vmCreator,
		},
		commonsteps.HTTPServerFromHTTPConfig(&b.config.HTTPConfig),
		&stepTypeBootCommand{
			BootConfig: b.config.BootConfig,
			Ctx:        b.config.Ctx,
		},
		&communicator.StepConnect{
			Config:    comm,
			Host:      commHost((*comm).Host()),
			SSHConfig: (*comm).SSHConfigFunc(),
		},
		&commonsteps.StepProvision{},
		&commonsteps.StepCleanupTempKeys{
			Comm: &b.config.Comm,
		},
		&stepRemoveCloudInitDrive{},
		&stepConvertToTemplate{},
		&stepFinalizeTemplateConfig{},
		&stepSuccess{},
	}
	preSteps := b.preSteps
	for idx := range b.config.ISOs {
		if b.config.ISOs[idx].ISODownloadPVE {
			preSteps = append(preSteps,
				&stepDownloadISOOnPVE{
					ISO: &b.config.ISOs[idx],
				},
			)
		} else {
			preSteps = append(preSteps,
				&commonsteps.StepCreateCD{
					Files:   b.config.ISOs[idx].CDConfig.CDFiles,
					Content: b.config.ISOs[idx].CDConfig.CDContent,
					Label:   b.config.ISOs[idx].CDConfig.CDLabel,
				},
				&commonsteps.StepDownload{
					Checksum:    b.config.ISOs[idx].ISOChecksum,
					Description: "ISO",
					Extension:   b.config.ISOs[idx].TargetExtension,
					ResultKey:   b.config.ISOs[idx].DownloadPathKey,
					TargetPath:  b.config.ISOs[idx].DownloadPathKey,
					Url:         b.config.ISOs[idx].ISOUrls,
				},
				&stepUploadISO{
					ISO: &b.config.ISOs[idx],
				},
			)
		}
	}

	steps := append(preSteps, coreSteps...)
	steps = append(steps, b.postSteps...)
	// Run the steps
	b.runner = commonsteps.NewRunner(steps, b.config.PackerConfig, ui)
	b.runner.Run(ctx, state)
	// If there was an error, return that
	if rawErr, ok := state.GetOk("error"); ok {
		return nil, rawErr.(error)
	}
	// If we were interrupted or cancelled, then just exit.
	if _, ok := state.GetOk(multistep.StateCancelled); ok {
		return nil, errors.New("build was cancelled")
	}

	// Verify that the template_id was set properly, otherwise we didn't progress through the last step
	tplID, ok := state.Get("template_id").(int)
	if !ok {
		return nil, fmt.Errorf("template ID could not be determined")
	}

	artifact := &Artifact{
		builderID:     b.id,
		templateID:    tplID,
		proxmoxClient: b.proxmoxClient,
		StateData:     map[string]interface{}{"generated_data": state.Get("generated_data")},
	}

	return artifact, nil
}

// Returns ssh_host or winrm_host (see communicator.Config.Host) config
// parameter when set, otherwise gets the host IP from running VM
func commHost(host string) func(state multistep.StateBag) (string, error) {
	if host != "" {
		return func(state multistep.StateBag) (string, error) {
			return host, nil
		}
	}
	return getVMIP
}

// Reads the first non-loopback interface's IP address from the VM.
// qemu-guest-agent package must be installed on the VM
func getVMIP(state multistep.StateBag) (string, error) {
	client := state.Get("proxmoxClient").(*proxmox.Client).New()
	config := state.Get("config").(*Config)
	vmRef := state.Get("vmRef").(*proxmox.VmRef)

	rawAdapters, agentState, err := client.QemuAgent.NetworkInterfaces(context.Background(), *vmRef)
	if err != nil {
		return "", err
	}
	if err := agentStateError(agentState); err != nil {
		return "", err
	}

	if config.VMInterface != "" {
		rawAdapter, ok := rawAdapters.SelectName(config.VMInterface)
		if !ok {
			return "", fmt.Errorf("interface %s not found in VM", config.VMInterface)
		}
		if ip := pickIP(rawAdapter.GetIpAddresses()); ip != nil {
			return ip.String(), nil
		}
		return "", fmt.Errorf("interface %s has no usable IP address", config.VMInterface)
	}

	var addresses []net.IP
	for _, adapter := range rawAdapters.Get() {
		addresses = append(addresses, adapter.IpAddresses...)
	}
	if ip := pickIP(addresses); ip != nil {
		return ip.String(), nil
	}
	return "", fmt.Errorf("found no IP addresses on VM")
}

// pickIP returns the first usable IPv4 address, or else the first usable IPv6 address, so dual-stack VMs keep
// connecting over IPv4 and IPv6-only VMs work. Unique local IPv6 addresses (fc00::/7) count as usable.
func pickIP(addresses []net.IP) net.IP {
	var v6 net.IP
	for _, ip := range addresses {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		if ip.To4() != nil {
			return ip
		}
		if v6 == nil && ip.To16() != nil {
			v6 = ip
		}
	}
	return v6
}

// agentStateError turns the guest agent states without data into errors, so the communicator step retries instead of
// reading interfaces that are not there yet.
func agentStateError(state proxmox.GuestAgentState) error {
	switch state {
	case proxmox.GuestAgentStateRunning:
		return nil
	case proxmox.GuestAgentStateNotRunning:
		return errors.New("guest agent is not running")
	case proxmox.GuestAgentStateVmNotRunning:
		return errors.New("VM is not running")
	default:
		return errors.New("guest agent state unknown")
	}
}
