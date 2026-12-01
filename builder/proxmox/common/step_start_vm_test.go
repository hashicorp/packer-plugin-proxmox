// Copyright IBM Corp. 2019, 2025
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Telmate/proxmox-api-go/proxmox"
	"github.com/hashicorp/packer-plugin-sdk/common"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
	"github.com/stretchr/testify/assert"
)

type startedVMCleanerMock struct {
	stopVm   func() (string, error)
	deleteVm func() (string, error)
}

func (m startedVMCleanerMock) StopVm(context.Context, *proxmox.VmRef) (string, error) {
	return m.stopVm()
}
func (m startedVMCleanerMock) DeleteVm(context.Context, *proxmox.VmRef) (string, error) {
	return m.deleteVm()
}

var _ startedVMCleaner = &startedVMCleanerMock{}

func TestCleanupStartVM(t *testing.T) {
	cs := []struct {
		name               string
		setVmRef           bool
		setSuccess         bool
		stopVMErr          error
		expectCallStopVM   bool
		deleteVMErr        error
		expectCallDeleteVM bool
	}{
		{
			name:             "when vmRef state is not set, nothing should happen",
			setVmRef:         false,
			expectCallStopVM: false,
		},
		{
			name:             "when success state is set, nothing should happen",
			setVmRef:         true,
			setSuccess:       true,
			expectCallStopVM: false,
		},
		{
			name:               "when not successful, vm should be stopped and deleted",
			setVmRef:           true,
			setSuccess:         false,
			expectCallStopVM:   true,
			expectCallDeleteVM: true,
		},
		{
			name:               "if stopping fails, DeleteVm should not be called",
			setVmRef:           true,
			setSuccess:         false,
			expectCallStopVM:   true,
			stopVMErr:          fmt.Errorf("some error"),
			expectCallDeleteVM: false,
		},
	}

	for _, c := range cs {
		t.Run(c.name, func(t *testing.T) {
			var stopWasCalled, deleteWasCalled bool

			cleaner := startedVMCleanerMock{
				stopVm: func() (string, error) {
					if !c.expectCallStopVM {
						t.Error("Did not expect StopVm to be called")
					}

					stopWasCalled = true
					return "", c.stopVMErr
				},
				deleteVm: func() (string, error) {
					if !c.expectCallDeleteVM {
						t.Error("Did not expect DeleteVm to be called")
					}

					deleteWasCalled = true
					return "", c.deleteVMErr
				},
			}

			state := new(multistep.BasicStateBag)
			state.Put("ui", packersdk.TestUi(t))
			state.Put("proxmoxClient", cleaner)
			if c.setVmRef {
				state.Put("vmRef", proxmox.NewVmRef(1))
			}
			if c.setSuccess {
				state.Put("success", "true")
			}

			step := stepStartVM{}
			step.Cleanup(state)

			if c.expectCallStopVM && !stopWasCalled {
				t.Error("Expected StopVm to be called, but it wasn't")
			}
			if c.expectCallDeleteVM && !deleteWasCalled {
				t.Error("Expected DeleteVm to be called, but it wasn't")
			}
		})
	}
}

type startVMMock struct {
	create      func(proxmox.ConfigQemu, multistep.StateBag) (*proxmox.VmRef, error)
	startVm     func(*proxmox.VmRef) (string, error)
	stopVm      func(*proxmox.VmRef) (string, error)
	getNextID   func() (proxmox.GuestID, error)
	getVmConfig func(vmr *proxmox.VmRef) (vmConfig map[string]interface{}, err error)
	getVmState  func(vmr *proxmox.VmRef) (vmState map[string]interface{}, err error)
	setVmConfig func(vmr *proxmox.VmRef, params map[string]interface{}) (interface{}, error)
	checkVmRef  func(vmr *proxmox.VmRef) (err error)
	getVmByName func(vmName proxmox.GuestName) (vmrs []*proxmox.VmRef, err error)
	deleteVm    func(vmr *proxmox.VmRef) (exitStatus string, err error)
}

var _ vmStarter = &startVMMock{}

func (m *startVMMock) Create(_ context.Context, config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
	return m.create(config, state)
}
func (m *startVMMock) StartVm(_ context.Context, vmRef *proxmox.VmRef) (string, error) {
	return m.startVm(vmRef)
}
func (m *startVMMock) StopVm(_ context.Context, vmRef *proxmox.VmRef) (string, error) {
	return m.stopVm(vmRef)
}
func (m *startVMMock) GetNextID(_ context.Context, _ *proxmox.GuestID) (proxmox.GuestID, error) {
	return m.getNextID()
}
func (m *startVMMock) GetVmConfig(_ context.Context, vmr *proxmox.VmRef) (map[string]interface{}, error) {
	return m.getVmConfig(vmr)
}
func (m *startVMMock) GetVmState(_ context.Context, vmr *proxmox.VmRef) (map[string]interface{}, error) {
	return m.getVmState(vmr)
}
func (m *startVMMock) SetVmConfig(vmr *proxmox.VmRef, params map[string]interface{}) (interface{}, error) {
	return m.setVmConfig(vmr, params)
}
func (m *startVMMock) CheckVmRef(_ context.Context, vmr *proxmox.VmRef) (err error) {
	return m.checkVmRef(vmr)
}
func (m *startVMMock) GetVmRefsByName(_ context.Context, vmName proxmox.GuestName) (vmrs []*proxmox.VmRef, err error) {
	return m.getVmByName(vmName)
}
func (m *startVMMock) DeleteVm(_ context.Context, vmr *proxmox.VmRef) (exitStatus string, err error) {
	return m.deleteVm(vmr)
}

func TestStartVM(t *testing.T) {
	// TODO: proxmox-api-go does a lot of manipulation on the input and does not
	// give any way to access the actual data it sends to the Proxmox server,
	// which means writing good tests here is quite hard. This test is mainly a
	// stub to revisit when we can write better tests.
	cs := []struct {
		name           string
		config         *Config
		expectedAction multistep.StepAction
	}{
		{
			name: "Example config from documentation works",
			config: &Config{
				Disks: []diskConfig{
					{
						Type:            "sata",
						Size:            "10G",
						StoragePool:     "local",
						StoragePoolType: "lvm",
					},
				},
				NICs: []NICConfig{
					{
						Bridge: "vmbr0",
					},
				},
			},
			expectedAction: multistep.ActionContinue,
		},
	}

	for _, c := range cs {
		t.Run(c.name, func(t *testing.T) {
			mock := &startVMMock{
				create: func(config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
					return proxmox.NewVmRef(100), nil
				},
				startVm: func(*proxmox.VmRef) (string, error) {
					return "", nil
				},
			}
			state := new(multistep.BasicStateBag)
			state.Put("ui", packersdk.TestUi(t))
			state.Put("config", c.config)
			state.Put("proxmoxClient", mock)
			s := stepStartVM{vmCreator: mock}

			action := s.Run(context.TODO(), state)
			if action != c.expectedAction {
				t.Errorf("Expected action %s, got %s", c.expectedAction, action)
			}
		})
	}
}

func TestStartVMWithForce(t *testing.T) {
	cs := []struct {
		name                 string
		config               *Config
		expectedCallToDelete bool
		expectedAction       multistep.StepAction
		mockGetVmRefsByName  func(vmName string) (vmrs []*proxmox.VmRef, err error)
		mockGetVmConfig      func(vmr *proxmox.VmRef) (map[string]interface{}, error)
	}{
		{
			name: "Delete existing VM when it's a template and force is enabled",
			config: &Config{
				PackerConfig: common.PackerConfig{
					PackerForce: true,
				},
				VMID: 100,
			},
			expectedCallToDelete: true,
			expectedAction:       multistep.ActionContinue,
			mockGetVmConfig: func(vmr *proxmox.VmRef) (map[string]interface{}, error) {
				// proxmox-api-go returns a float for "template"
				return map[string]interface{}{"template": 1.0}, nil
			},
		},
		{
			name: "Don't delete VM when it's not a template",
			config: &Config{
				PackerConfig: common.PackerConfig{
					PackerForce: true,
				},
				VMID: 100,
			},
			expectedCallToDelete: false,
			expectedAction:       multistep.ActionHalt,
			mockGetVmConfig: func(vmr *proxmox.VmRef) (map[string]interface{}, error) {
				return map[string]interface{}{}, nil
			},
		},
		{
			name: "Don't delete VM when force disabled",
			config: &Config{
				PackerConfig: common.PackerConfig{
					PackerForce: false,
				},
				VMID: 100,
			},
			expectedCallToDelete: false,
			expectedAction:       multistep.ActionContinue,
			mockGetVmConfig: func(vmr *proxmox.VmRef) (map[string]interface{}, error) {
				return map[string]interface{}{"template": 1.0}, nil
			},
		},
		{
			name: "Don't delete VM when name isn't unique",
			config: &Config{
				PackerConfig: common.PackerConfig{
					PackerForce: true,
				},
				VMName: "mockVM",
			},
			expectedCallToDelete: false,
			expectedAction:       multistep.ActionHalt,
			mockGetVmRefsByName: func(vmName string) (vmrs []*proxmox.VmRef, err error) {
				return []*proxmox.VmRef{
					proxmox.NewVmRef(100),
					proxmox.NewVmRef(101),
				}, nil
			},
			mockGetVmConfig: func(vmr *proxmox.VmRef) (map[string]interface{}, error) {
				return map[string]interface{}{"template": 1.0}, nil
			},
		},
		{
			name: "delete VM when name is unique",
			config: &Config{
				PackerConfig: common.PackerConfig{
					PackerForce: true,
				},
				VMName: "mockVM",
			},
			expectedCallToDelete: true,
			expectedAction:       multistep.ActionContinue,
			mockGetVmRefsByName: func(vmName string) (vmrs []*proxmox.VmRef, err error) {
				return []*proxmox.VmRef{
					proxmox.NewVmRef(100),
				}, nil
			},
			mockGetVmConfig: func(vmr *proxmox.VmRef) (map[string]interface{}, error) {
				return map[string]interface{}{"template": 1.0}, nil
			},
		},
	}

	for _, c := range cs {
		t.Run(c.name, func(t *testing.T) {
			deleteWasCalled := false
			mock := &startVMMock{
				create: func(config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
					return proxmox.NewVmRef(100), nil
				},
				startVm: func(*proxmox.VmRef) (string, error) {
					return "", nil
				},
				checkVmRef: func(vmr *proxmox.VmRef) (err error) {
					return nil
				},
				getVmByName: func(vmName proxmox.GuestName) (vmrs []*proxmox.VmRef, err error) {
					return c.mockGetVmRefsByName(string(vmName))
				},
				getVmConfig: func(vmr *proxmox.VmRef) (config map[string]interface{}, err error) {
					return c.mockGetVmConfig(vmr)
				},
				getVmState: func(vmr *proxmox.VmRef) (map[string]interface{}, error) {
					return map[string]interface{}{"status": "stopped"}, nil
				},
				deleteVm: func(vmr *proxmox.VmRef) (exitStatus string, err error) {
					deleteWasCalled = true
					return "", nil
				},
			}
			state := new(multistep.BasicStateBag)
			state.Put("ui", packersdk.TestUi(t))
			state.Put("config", c.config)
			state.Put("proxmoxClient", mock)
			s := stepStartVM{vmCreator: mock}

			action := s.Run(context.TODO(), state)
			if action != c.expectedAction {
				t.Errorf("Expected action %s, got %s", c.expectedAction, action)
			}
			if deleteWasCalled && !c.expectedCallToDelete {
				t.Error("didn't expect call of deleteVm")
			}
			if !deleteWasCalled && c.expectedCallToDelete {
				t.Error("Expected call of deleteVm")
			}
		})
	}
}

func TestStartVM_AssertInitialQuemuConfig(t *testing.T) {
	testCases := []struct {
		name             string
		config           *Config
		assertQemuConfig func(t *testing.T, config proxmox.ConfigQemu)
	}{
		{
			name: "Inverts HideROMBAR value for PCI devices",
			config: &Config{
				PCIDevices: []pciDeviceConfig{
					{
						Host:       "0000:00:1f.0",
						HideROMBAR: false,
					},
				},
			},
			assertQemuConfig: func(t *testing.T, config proxmox.ConfigQemu) {
				assert.Equal(t, "0000:00:1f.0", config.PciDevices[0].Raw.ID.String())
				assert.Equal(t, true, *config.PciDevices[0].Raw.ROMbar)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			startVMWasCalled := false
			qemuConfig := proxmox.ConfigQemu{}
			mock := &startVMMock{
				create: func(config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
					qemuConfig = config
					return proxmox.NewVmRef(100), nil
				},
				startVm: func(*proxmox.VmRef) (string, error) {
					startVMWasCalled = true
					return "", nil
				},
			}
			state := new(multistep.BasicStateBag)
			state.Put("ui", packersdk.TestUi(t))
			state.Put("config", tc.config)
			state.Put("proxmoxClient", mock)
			s := stepStartVM{vmCreator: mock}

			action := s.Run(context.TODO(), state)
			if action != multistep.ActionContinue {
				t.Errorf("Expected action continue, got %s", action)
			}
			if !startVMWasCalled {
				t.Error("Expect a call of startVm")
			}
			tc.assertQemuConfig(t, qemuConfig)
		})
	}
}

func TestGenerateProxmoxDisks(t *testing.T) {
	tests := []struct {
		name             string
		disks            []diskConfig
		isos             []ISOsConfig
		clonesourcedisks []string
		expectedToFail   bool
		expectOutput     *proxmox.QemuStorages
	}{
		{
			"plain config, no special option set",
			[]diskConfig{
				{
					Type:              "scsi",
					StoragePool:       "local-lvm",
					Size:              "10G",
					CacheMode:         "none",
					DiskFormat:        "qcow2",
					IOThread:          false,
					Discard:           false,
					SSD:               false,
					ExcludeFromBackup: false,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{
					Disk_0: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO(""),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							EmulateSSD:      false,
							IOThread:        false,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				VirtIO: &proxmox.QemuVirtIODisks{},
			},
		},
		{
			"scsi + iothread, iothread should be true",
			[]diskConfig{
				{
					Type:              "scsi",
					StoragePool:       "local-lvm",
					Size:              "10G",
					CacheMode:         "none",
					DiskFormat:        "qcow2",
					IOThread:          true,
					Discard:           false,
					SSD:               false,
					ExcludeFromBackup: false,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{
					Disk_0: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO(""),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							EmulateSSD:      false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				VirtIO: &proxmox.QemuVirtIODisks{},
			},
		},
		{
			"virtio + iothread, iothread should be true",
			[]diskConfig{
				{
					Type:              "virtio",
					StoragePool:       "local-lvm",
					Size:              "10G",
					CacheMode:         "none",
					DiskFormat:        "qcow2",
					IOThread:          true,
					Discard:           false,
					SSD:               false,
					ExcludeFromBackup: false,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{},
				VirtIO: &proxmox.QemuVirtIODisks{
					Disk_0: &proxmox.QemuVirtIOStorage{
						Disk: &proxmox.QemuVirtIODisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO(""),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
			},
		},
		{
			"asyncio is native",
			[]diskConfig{
				{
					Type:              "virtio",
					StoragePool:       "local-lvm",
					Size:              "10G",
					CacheMode:         "none",
					DiskFormat:        "qcow2",
					AsyncIO:           "native",
					IOThread:          true,
					Discard:           false,
					SSD:               false,
					ExcludeFromBackup: false,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{},
				VirtIO: &proxmox.QemuVirtIODisks{
					Disk_0: &proxmox.QemuVirtIOStorage{
						Disk: &proxmox.QemuVirtIODisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO("native"),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
			},
		},
		{
			"exclude disk from backup",
			[]diskConfig{
				{
					Type:              "virtio",
					StoragePool:       "local-lvm",
					Size:              "10G",
					CacheMode:         "none",
					DiskFormat:        "qcow2",
					IOThread:          true,
					Discard:           false,
					SSD:               false,
					ExcludeFromBackup: true,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{},
				VirtIO: &proxmox.QemuVirtIODisks{
					Disk_0: &proxmox.QemuVirtIOStorage{
						Disk: &proxmox.QemuVirtIODisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          false,
							Replicate:       true,
						},
					},
				},
			},
		},
		{
			"overallocate ide, should error",
			[]diskConfig{
				{
					Type:        "ide",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
			},
			[]ISOsConfig{},
			[]string{
				"ide0",
				"ide1",
				"ide2",
				"ide3",
			},
			true,
			&proxmox.QemuStorages{},
		},
		{
			"overallocate sata, should error",
			[]diskConfig{
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
			},
			[]ISOsConfig{
				{
					Type:    "sata",
					ISOFile: "local:iso/test.iso",
				},
			},
			[]string{
				"sata0",
			},
			true,
			&proxmox.QemuStorages{},
		},
		{
			"overallocate scsi, should error",
			[]diskConfig{
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
			},
			[]ISOsConfig{
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
				{
					Type:    "scsi",
					ISOFile: "local:iso/test.iso",
				},
			},
			[]string{
				"scsi0",
				"scsi1",
				"scsi2",
				"scsi3",
				"scsi4",
				"scsi5",
				"scsi6",
				"scsi7",
				"scsi8",
				"scsi9",
				"scsi10",
				"scsi11",
			},
			true,
			&proxmox.QemuStorages{},
		},
		{
			"overallocate virtio, should error",
			[]diskConfig{
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
			},
			[]ISOsConfig{},
			[]string{
				"virtio0",
				"virtio1",
				"virtio2",
				"virtio3",
				"virtio4",
				"virtio5",
				"virtio6",
				"virtio7",
				"virtio8",
				"virtio9",
				"virtio10",
				"virtio11",
				"virtio12",
			},
			true,
			&proxmox.QemuStorages{},
		},
		{
			"bunch of disks, should be defined in the discovery order",
			[]diskConfig{
				{
					Type:        "ide",
					StoragePool: "local-lvm",
					Size:        "10G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "ide",
					StoragePool: "local-lvm",
					Size:        "12G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "13G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "14G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "15G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "16G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "17G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide: &proxmox.QemuIdeDisks{
					Disk_0: &proxmox.QemuIdeStorage{
						Disk: &proxmox.QemuIdeDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_1: &proxmox.QemuIdeStorage{
						Disk: &proxmox.QemuIdeDisk{
							SizeInKibibytes: 12582912,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				Sata: &proxmox.QemuSataDisks{
					Disk_0: &proxmox.QemuSataStorage{
						Disk: &proxmox.QemuSataDisk{
							SizeInKibibytes: 11534336,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_1: &proxmox.QemuSataStorage{
						Disk: &proxmox.QemuSataDisk{
							SizeInKibibytes: 13631488,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				Scsi: &proxmox.QemuScsiDisks{
					Disk_0: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 14680064,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_1: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 16777216,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				VirtIO: &proxmox.QemuVirtIODisks{
					Disk_0: &proxmox.QemuVirtIOStorage{
						Disk: &proxmox.QemuVirtIODisk{
							SizeInKibibytes: 15728640,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_1: &proxmox.QemuVirtIOStorage{
						Disk: &proxmox.QemuVirtIODisk{
							SizeInKibibytes: 17825792,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
			},
		},
		{
			"bunch of disks, Additional ISOs",
			[]diskConfig{
				{
					Type:        "ide",
					StoragePool: "local-lvm",
					Size:        "10G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "11G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "ide",
					StoragePool: "local-lvm",
					Size:        "12G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "ide",
					StoragePool: "local-lvm",
					Size:        "10G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "sata",
					StoragePool: "local-lvm",
					Size:        "13G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "14G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					IOThread:    true,
				},
			},
			[]ISOsConfig{
				{
					Type:    "sata",
					ISOFile: "local:iso/test.iso",
				},
			},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide: &proxmox.QemuIdeDisks{
					Disk_0: &proxmox.QemuIdeStorage{
						Disk: &proxmox.QemuIdeDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_1: &proxmox.QemuIdeStorage{
						Disk: &proxmox.QemuIdeDisk{
							SizeInKibibytes: 12582912,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_2: &proxmox.QemuIdeStorage{
						Disk: &proxmox.QemuIdeDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				Sata: &proxmox.QemuSataDisks{
					Disk_0: &proxmox.QemuSataStorage{
						Disk: &proxmox.QemuSataDisk{
							SizeInKibibytes: 11534336,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_1: &proxmox.QemuSataStorage{
						Disk: &proxmox.QemuSataDisk{
							SizeInKibibytes: 13631488,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							Backup:          true,
							Replicate:       true,
						},
					},
					Disk_2: &proxmox.QemuSataStorage{
						CdRom: &proxmox.QemuCdRom{
							Iso: &proxmox.IsoFile{
								File:    "test.iso",
								Storage: "local",
							},
						},
					},
				},
				Scsi: &proxmox.QemuScsiDisks{
					Disk_0: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 14680064,
							Storage:         "local-lvm",
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Discard:         false,
							IOThread:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				VirtIO: &proxmox.QemuVirtIODisks{},
			},
		},
		{
			"scsi read_only should set ReadOnly",
			[]diskConfig{
				{
					Type:        "scsi",
					StoragePool: "local-lvm",
					Size:        "10G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					ReadOnly:    true,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{
					Disk_0: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO(""),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							ReadOnly:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
				VirtIO: &proxmox.QemuVirtIODisks{},
			},
		},
		{
			"virtio read_only should set ReadOnly",
			[]diskConfig{
				{
					Type:        "virtio",
					StoragePool: "local-lvm",
					Size:        "10G",
					CacheMode:   "none",
					DiskFormat:  "qcow2",
					ReadOnly:    true,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{},
				VirtIO: &proxmox.QemuVirtIODisks{
					Disk_0: &proxmox.QemuVirtIOStorage{
						Disk: &proxmox.QemuVirtIODisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO(""),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							ReadOnly:        true,
							Backup:          true,
							Replicate:       true,
						},
					},
				},
			},
		},
		{
			"skip_replication disables replication",
			[]diskConfig{
				{
					Type:            "scsi",
					StoragePool:     "local-lvm",
					Size:            "10G",
					CacheMode:       "none",
					DiskFormat:      "qcow2",
					SkipReplication: true,
				},
			},
			[]ISOsConfig{},
			[]string{},
			false,
			&proxmox.QemuStorages{
				Ide:  &proxmox.QemuIdeDisks{},
				Sata: &proxmox.QemuSataDisks{},
				Scsi: &proxmox.QemuScsiDisks{
					Disk_0: &proxmox.QemuScsiStorage{
						Disk: &proxmox.QemuScsiDisk{
							SizeInKibibytes: 10485760,
							Storage:         "local-lvm",
							AsyncIO:         proxmox.QemuDiskAsyncIO(""),
							Cache:           proxmox.QemuDiskCache("none"),
							Format:          proxmox.QemuDiskFormat("qcow2"),
							Backup:          true,
							Replicate:       false,
						},
					},
				},
				VirtIO: &proxmox.QemuVirtIODisks{},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err, _, devs := generateProxmoxDisks(tt.disks, tt.isos, tt.clonesourcedisks)

			if tt.expectedToFail && err == nil {
				t.Error("expected config preparation to fail, but no error occured")
			}

			if !tt.expectedToFail && err != nil {
				t.Errorf("expected config preparation to succeed, but %s", err.Error())
			}

			if !tt.expectedToFail {
				assert.Equal(t, devs, tt.expectOutput)
			}
		})
	}
}

func TestGenerateBoot(t *testing.T) {
	assert.Nil(t, generateBoot(""))
	assert.Equal(t, &proxmox.BootOrder{"virtio0", "ide2", "net0"}, generateBoot("order=virtio0;ide2;net0"))
	assert.NoError(t, generateBoot("order=virtio0;ide2;net0").Validate())
}

func TestGenerateProxmoxRng0(t *testing.T) {
	assert.Nil(t, generateProxmoxRng0(rng0Config{}))

	rng := generateProxmoxRng0(rng0Config{Source: "/dev/urandom", MaxBytes: 1024, Period: 1000})
	assert.Equal(t, "/dev/urandom", rng.Source.String())
	assert.Equal(t, uint(1024), *rng.Limit)
	assert.Equal(t, time.Second, *rng.Period)
	assert.NoError(t, rng.Validate(nil))
}

func TestGenerateProxmoxEfi(t *testing.T) {
	assert.Nil(t, generateProxmoxEfi(efiConfig{}))

	efi := generateProxmoxEfi(efiConfig{EFIStoragePool: "local-lvm", EFIType: "4m", PreEnrolledKeys: true})
	assert.Equal(t, proxmox.StorageName("local-lvm"), *efi.Storage)
	assert.Equal(t, proxmox.EfiDiskType4M, *efi.Type)
	assert.True(t, *efi.PreEnrolledKeys)
	assert.NoError(t, efi.Validate(nil))
}

func TestRepeatableMAC(t *testing.T) {
	// The value proxmox-api-go generated before it dropped "repeatable", so existing templates keep their MAC.
	assert.Equal(t, "00:18:59:e7:c0:01", repeatableMAC(998912, 1).String())

	nics, errs := generateProxmoxNetworkAdapters([]NICConfig{{Bridge: "vmbr0", MACAddress: "repeatable"}, {Bridge: "vmbr0", MACAddress: "repeatable"}}, 100)
	assert.Nil(t, errs)
	assert.Equal(t, "00:18:59:00:0c:80", nics[0].MAC.String())
	assert.Equal(t, "00:18:59:00:0c:81", nics[1].MAC.String())

	_, errs = generateProxmoxNetworkAdapters([]NICConfig{{Bridge: "vmbr0", MACAddress: "not-a-mac"}}, 100)
	assert.NotNil(t, errs)
}

func TestStartVMRepeatableMACGetsID(t *testing.T) {
	var created proxmox.ConfigQemu
	mock := &startVMMock{
		getNextID: func() (proxmox.GuestID, error) { return 4242, nil },
		create: func(config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
			created = config
			return proxmox.NewVmRef(*config.ID), nil
		},
		startVm: func(*proxmox.VmRef) (string, error) { return "", nil },
	}
	state := new(multistep.BasicStateBag)
	state.Put("ui", packersdk.TestUi(t))
	state.Put("config", &Config{NICs: []NICConfig{{Bridge: "vmbr0", MACAddress: "repeatable"}}})
	state.Put("proxmoxClient", mock)

	s := stepStartVM{vmCreator: mock}
	assert.Equal(t, multistep.ActionContinue, s.Run(context.Background(), state))
	assert.Equal(t, proxmox.GuestID(4242), *created.ID)
	assert.Equal(t, repeatableMAC(4242, 0).String(), created.Networks[0].MAC.String())
}

func TestGenerateRawPCIDevices(t *testing.T) {
	devices := []pciDeviceConfig{
		{Host: "0000:01:00.0", PCIe: true},
		{Host: "0000:02:00.0", MDEV: "nvidia-63", ROMFile: "vbios.bin", XVGA: true},
		{Mapping: "igpu", LegacyIGD: true, HideROMBAR: true},
	}
	assert.Equal(t, map[string]interface{}{
		"hostpci1": "host=0000:02:00.0,mdev=nvidia-63,romfile=vbios.bin,pcie=0,rombar=1,x-vga=1,legacy-igd=0",
		"hostpci2": "mapping=igpu,pcie=0,rombar=0,x-vga=0,legacy-igd=1",
	}, generateRawPCIDevices(devices))

	pci := generateProxmoxPCIDeviceMap(devices)
	assert.Contains(t, pci, proxmox.QemuPciID(0))
	assert.NotContains(t, pci, proxmox.QemuPciID(1), "raw devices are not also sent through proxmox-api-go")
	assert.NotContains(t, pci, proxmox.QemuPciID(2))
}

func TestStartVMWritesRawPCIDevices(t *testing.T) {
	var written map[string]interface{}
	mock := &startVMMock{
		create: func(config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
			return proxmox.NewVmRef(100), nil
		},
		startVm: func(*proxmox.VmRef) (string, error) { return "", nil },
		setVmConfig: func(_ *proxmox.VmRef, params map[string]interface{}) (interface{}, error) {
			written = params
			return nil, nil
		},
	}
	state := new(multistep.BasicStateBag)
	state.Put("ui", packersdk.TestUi(t))
	state.Put("config", &Config{PCIDevices: []pciDeviceConfig{{Host: "0000:02:00.0", MDEV: "nvidia-63"}}})
	state.Put("proxmoxClient", mock)

	s := stepStartVM{vmCreator: mock}
	assert.Equal(t, multistep.ActionContinue, s.Run(context.Background(), state))
	assert.Equal(t, "host=0000:02:00.0,mdev=nvidia-63,pcie=0,rombar=1,x-vga=0,legacy-igd=0", written["hostpci0"])
}

func TestGenerateProxmoxDisksInvalidISOFile(t *testing.T) {
	isos := []ISOsConfig{{Type: "ide", Index: "2", ISOFile: "local:OPNsense-25.7-dvd-amd64.iso"}}
	errs, _, _ := generateProxmoxDisks(nil, isos, nil)
	assert.NotNil(t, errs, "a malformed iso_file is an error, not a panic")
}

func TestStartVMCPUOptions(t *testing.T) {
	for _, tc := range []struct {
		cpuType   string
		wantModel proxmox.CpuType
		wantRaw   interface{}
	}{
		{cpuType: "EPYC-Genoa", wantModel: "EPYC-Genoa"},
		{cpuType: "EPYC-Genoa,flags=+nested-virt;+aes", wantModel: "EPYC-Genoa", wantRaw: "EPYC-Genoa,flags=+nested-virt;+aes"},
		{cpuType: "host,hidden=1", wantModel: "host", wantRaw: "host,hidden=1"},
	} {
		t.Run(tc.cpuType, func(t *testing.T) {
			var created proxmox.ConfigQemu
			var written map[string]interface{}
			mock := &startVMMock{
				create: func(config proxmox.ConfigQemu, state multistep.StateBag) (*proxmox.VmRef, error) {
					created = config
					return proxmox.NewVmRef(100), nil
				},
				startVm: func(*proxmox.VmRef) (string, error) { return "", nil },
				setVmConfig: func(_ *proxmox.VmRef, params map[string]interface{}) (interface{}, error) {
					written = params
					return nil, nil
				},
			}
			state := new(multistep.BasicStateBag)
			state.Put("ui", packersdk.TestUi(t))
			state.Put("config", &Config{CPUType: tc.cpuType})
			state.Put("proxmoxClient", mock)

			s := stepStartVM{vmCreator: mock}
			assert.Equal(t, multistep.ActionContinue, s.Run(context.Background(), state))
			assert.Equal(t, tc.wantModel, *created.CPU.Type)
			assert.Equal(t, tc.wantRaw, written["cpu"])
		})
	}
}

func TestGenerateProxmoxDisksIndex(t *testing.T) {
	disk := func(index, size string) diskConfig {
		return diskConfig{Type: "scsi", StoragePool: "local-lvm", Size: size, DiskFormat: "raw", Index: index}
	}

	// The clone source has scsi0; an indexed disk updates it, an unindexed one is added after it.
	errs, _, storages := generateProxmoxDisks([]diskConfig{disk("", "5G"), disk("0", "40G")}, nil, []string{"scsi0"})
	assert.Nil(t, errs)
	assert.Equal(t, proxmox.QemuDiskSize(40*1048576), storages.Scsi.Disk_0.Disk.SizeInKibibytes)
	assert.Equal(t, proxmox.QemuDiskSize(5*1048576), storages.Scsi.Disk_1.Disk.SizeInKibibytes)

	// An unindexed disk does not take the slot an indexed disk names, whatever the order.
	errs, _, storages = generateProxmoxDisks([]diskConfig{disk("", "5G"), disk("0", "40G")}, nil, nil)
	assert.Nil(t, errs)
	assert.Equal(t, proxmox.QemuDiskSize(40*1048576), storages.Scsi.Disk_0.Disk.SizeInKibibytes)

	errs, _, _ = generateProxmoxDisks([]diskConfig{disk("1", "5G"), disk("1", "6G")}, nil, nil)
	assert.ErrorContains(t, errs, "scsi1 is assigned twice")

	errs, _, _ = generateProxmoxDisks([]diskConfig{disk("31", "5G")}, nil, nil)
	assert.ErrorContains(t, errs, "out of range")
}
