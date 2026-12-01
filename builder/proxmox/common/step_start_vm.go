// Copyright IBM Corp. 2019, 2025
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"context"
	"fmt"
	"log"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Telmate/proxmox-api-go/proxmox"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
)

// stepStartVM takes the given configuration and starts a VM on the given Proxmox node.
//
// It sets the vmRef state which is used throughout the later steps to reference the VM
// in API calls.
type stepStartVM struct {
	vmCreator ProxmoxVMCreator
}

type ProxmoxVMCreator interface {
	Create(context.Context, proxmox.ConfigQemu, multistep.StateBag) (*proxmox.VmRef, error)
}
type vmStarter interface {
	CheckVmRef(ctx context.Context, vmr *proxmox.VmRef) (err error)
	DeleteVm(ctx context.Context, vmr *proxmox.VmRef) (exitStatus string, err error)
	GetNextID(ctx context.Context, startID *proxmox.GuestID) (proxmox.GuestID, error)
	GetVmConfig(ctx context.Context, vmr *proxmox.VmRef) (vmConfig map[string]interface{}, err error)
	GetVmRefsByName(ctx context.Context, vmName proxmox.GuestName) (vmrs []*proxmox.VmRef, err error)
	GetVmState(ctx context.Context, vmr *proxmox.VmRef) (vmState map[string]interface{}, err error)
	SetVmConfig(vmr *proxmox.VmRef, params map[string]interface{}) (interface{}, error)
	StartVm(ctx context.Context, vmr *proxmox.VmRef) (string, error)
	StopVm(ctx context.Context, vmr *proxmox.VmRef) (string, error)
}

var _ vmStarter = &proxmox.Client{}

// Check if the given builder configuration maps to an existing VM template on the Proxmox cluster.
// Returns an empty *proxmox.VmRef when no matching ID or name is found.
func getExistingTemplate(ctx context.Context, c *Config, client vmStarter) (*proxmox.VmRef, error) {
	vmRef := &proxmox.VmRef{}
	if c.VMID > 0 {
		log.Printf("looking up VM with ID %d", c.VMID)
		vmRef = proxmox.NewVmRef(proxmox.GuestID(c.VMID))
		err := client.CheckVmRef(ctx, vmRef)
		if err != nil {
			// expect an error if no VM is found
			// the error string is defined in GetVmInfo() of proxmox-api-go
			notFoundError := fmt.Sprintf("vm '%d' not found", c.VMID)
			if err.Error() == notFoundError {
				log.Println(err.Error())
				return &proxmox.VmRef{}, nil
			}
			return &proxmox.VmRef{}, err
		}
		log.Printf("found VM with ID %d", vmRef.VmId())
	} else {
		// Fall back to VMName when TemplateName is not set, matching the
		// behaviour in stepFinalizeTemplateConfig where VMName is used as
		// the default template name.
		templateName := c.TemplateName
		if templateName == "" {
			templateName = c.VMName
		}
		log.Printf("looking up VMs with name '%s'", templateName)
		vmRefs, err := client.GetVmRefsByName(ctx, proxmox.GuestName(templateName))
		if err != nil {
			// expect an error if no VMs are found
			// the error string is defined in GetVmRefsByName() of proxmox-api-go
			notFoundError := fmt.Sprintf("vm '%s' not found", templateName)
			if err.Error() == notFoundError {
				log.Println(err.Error())
				return &proxmox.VmRef{}, nil
			}
			return &proxmox.VmRef{}, err
		}
		if len(vmRefs) > 1 {
			vmIDs := []proxmox.GuestID{}
			for _, vmr := range vmRefs {
				vmIDs = append(vmIDs, vmr.VmId())
			}
			return &proxmox.VmRef{}, fmt.Errorf("found multiple VMs with name '%s', IDs: %v", templateName, vmIDs)
		}
		vmRef = vmRefs[0]
		log.Printf("found VM with name '%s' (ID: %d)", templateName, vmRef.VmId())
	}
	log.Printf("check if VM %d is a template", vmRef.VmId())
	vmConfig, err := client.GetVmConfig(ctx, vmRef)
	if err != nil {
		return &proxmox.VmRef{}, err
	}
	log.Printf("VM %d template: %d", vmRef.VmId(), vmConfig["template"])
	if vmConfig["template"] == nil {
		return &proxmox.VmRef{}, fmt.Errorf("found matching VM (ID: %d, name: %s), but it is not a template", vmRef.VmId(), vmConfig["name"])
	}
	return vmRef, nil
}

func (s *stepStartVM) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packersdk.Ui)
	client := state.Get("proxmoxClient").(vmStarter)
	c := state.Get("config").(*Config)

	kvm := !c.DisableKVM

	errs, warnings, disks := generateProxmoxDisks(c.Disks, c.ISOs, c.CloneSourceDisks)
	if errs != nil && len(errs.Errors) > 0 {
		state.Put("error", errs)
		ui.Error(errs.Error())
		return multistep.ActionHalt
	}
	if len(warnings) > 0 {
		for idx := range warnings {
			ui.Sayf("Warning: %s", warnings[idx])
		}
	}

	// A repeatable MAC address is derived from the VM ID, so the ID must be known before the VM is created.
	vmID := proxmox.GuestID(c.VMID)
	if vmID == 0 && slices.ContainsFunc(c.NICs, func(n NICConfig) bool { return n.MACAddress == "repeatable" }) {
		ui.Say("No VM ID given, getting next free from Proxmox for the repeatable MAC address")
		var err error
		vmID, err = client.GetNextID(ctx, nil)
		if err != nil {
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}
	}

	nics, errs := generateProxmoxNetworkAdapters(c.NICs, vmID)
	if errs != nil && len(errs.Errors) > 0 {
		state.Put("error", errs)
		ui.Error(errs.Error())
		return multistep.ActionHalt
	}

	var description = "Packer ephemeral build VM"

	config := proxmox.ConfigQemu{
		Node:    new(proxmox.NodeName(c.Node)),
		Name:    new(proxmox.GuestName(c.VMName)),
		Agent:   generateAgentConfig(c.GuestAgent),
		QemuKVM: &kvm,
		Tags:    generateTags(c.Tags),
		Boot:    generateBoot(c.Boot),
		CPU: &proxmox.QemuCPU{
			Cores:   (*proxmox.QemuCpuCores)(&c.Cores),
			Sockets: (*proxmox.QemuCpuSockets)(&c.Sockets),
			Numa:    &c.Numa,
			Type:    new(proxmox.CpuType(cpuModel(c.CPUType))),
		},
		Description: &description,
		Memory: &proxmox.QemuMemory{
			CapacityMiB: (*proxmox.QemuMemoryCapacity)(&c.Memory),
		},
		QemuOs:           c.OS,
		Bios:             c.BIOS,
		EfiDisk:          generateProxmoxEfi(c.EFIConfig),
		Machine:          c.Machine,
		RandomnessDevice: generateProxmoxRng0(c.Rng0),
		TPM:              generateProxmoxTpm(c.TPMConfig),
		QemuVga:          generateProxmoxVga(c.VGA),
		Networks:         nics,
		Disks:            disks,
		PciDevices:       generateProxmoxPCIDeviceMap(c.PCIDevices),
		Serials:          generateProxmoxSerials(c.Serials),
		Scsihw:           c.SCSIController,
		StartAtNodeBoot:  &c.Onboot,
		Args:             c.AdditionalArgs,
		Pool:             (*proxmox.PoolName)(&c.Pool),
	}

	// 0 disables the ballooning device, which is useful for all VMs
	// and should be kept enabled by default.
	// See https://github.com/hashicorp/packer-plugin-proxmox/issues/127#issuecomment-1464030102
	if c.BalloonMinimum > 0 {
		config.Memory.MinimumCapacityMiB = (*proxmox.QemuMemoryBalloonCapacity)(&c.BalloonMinimum)
	}

	if c.PackerForce {
		ui.Say("Force set, checking for existing artifact on PVE cluster")
		vmRef, err := getExistingTemplate(ctx, c, client)
		if err != nil {
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}
		if vmRef.VmId() != 0 {
			ui.Say(fmt.Sprintf("found existing resource with ID %d on PVE node %s, deleting it", vmRef.VmId(), vmRef.Node()))
			// If building a VM artifact and c.PackerForce is true,
			// running VMs can't be deleted. Stop before deleting.
			vmState, err := client.GetVmState(ctx, vmRef)
			if err != nil {
				state.Put("error", err)
				ui.Error(fmt.Sprintf("error getting VM state: %s", err.Error()))
				return multistep.ActionHalt
			}
			if vmState["status"] == "running" {
				log.Printf("VM %d running, stopping for deletion", vmRef.VmId())
				_, err = client.StopVm(ctx, vmRef)
				if err != nil {
					state.Put("error", err)
					ui.Error(fmt.Sprintf("error stopping resource: %s", err.Error()))
					return multistep.ActionHalt
				}
			}
			_, err = client.DeleteVm(ctx, vmRef)
			if err != nil {
				state.Put("error", err)
				ui.Error(fmt.Sprintf("error deleting resource: %s", err.Error()))
				return multistep.ActionHalt
			}
			ui.Say(fmt.Sprintf("Successfully deleted %d", vmRef.VmId()))
		} else {
			ui.Say("No existing artifact found")
		}
	}

	ui.Say("Creating VM")
	if vmID == 0 {
		ui.Say("No VM ID given, getting next free from Proxmox")
	} else {
		config.ID = &vmID
	}
	if c.Pool != "" {
		config.Pool = new(proxmox.PoolName(c.Pool))
	}
	// The original race condition is fixed.
	vmr, err := s.vmCreator.Create(ctx, config, state)
	if err != nil {
		err = fmt.Errorf("error creating VM: %s", err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	raw := generateRawPCIDevices(c.PCIDevices)
	if strings.Contains(c.CPUType, ",") {
		raw["cpu"] = c.CPUType
	}
	if len(raw) > 0 {
		if _, err := client.SetVmConfig(vmr, raw); err != nil {
			err = fmt.Errorf("error setting PCI devices or CPU options: %s", err)
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}
	}

	// Store the vm id for later
	state.Put("vmRef", vmr)
	// instance_id is the generic term used so that users can have access to the
	// instance id inside of the provisioners, used in step_provision.
	// Note that this is just the VMID, we do not keep the node, pool and other
	// info available in the vmref type.
	state.Put("instance_id", int(vmr.VmId()))

	ui.Say("Starting VM")
	_, err = client.StartVm(ctx, vmr)
	if err != nil {
		err := fmt.Errorf("error starting VM: %s", err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	return multistep.ActionContinue
}

func generateAgentConfig(agent agentConfig) *proxmox.QemuGuestAgent {
	cfg := proxmox.QemuGuestAgent{Enable: new(agent.Enabled.True())}
	if agent.Type != "" {
		cfg.Type = new(proxmox.QemuGuestAgentType(agent.Type))
	}
	if agent.DisableFreeze {
		cfg.Freeze = new(false)
	}
	if agent.FsTrim {
		cfg.FsTrim = new(true)
	}
	return &cfg
}

func generateTags(rawTags string) *proxmox.Tags {
	tags := make(proxmox.Tags, 0)
	if rawTags == "" {
		return &tags
	}
	tagArray := strings.Split(rawTags, ";")
	for _, tag := range tagArray {
		tags = append(tags, proxmox.Tag(tag))
	}
	return &tags
}

// Boot priority, example: "order=virtio0;ide2;net0", virtio0:Disk0 -> ide0:CDROM -> net0:Network
func generateBoot(rawBoot string) *proxmox.BootOrder {
	if rawBoot == "" {
		return nil
	}
	raws := strings.Split(strings.TrimPrefix(rawBoot, "order="), ";")
	order := make(proxmox.BootOrder, len(raws))
	for i := range raws {
		order[i] = proxmox.BootDevice(raws[i])
	}
	return &order
}

func generateProxmoxNetworkAdapters(nics []NICConfig, vmID proxmox.GuestID) (proxmox.QemuNetworkInterfaces, *packersdk.MultiError) {
	devs := make(proxmox.QemuNetworkInterfaces)
	for i := range nics {
		var dev proxmox.QemuNetworkInterface
		if v := nics[i].Model; v != "" {
			tmp := proxmox.QemuNetworkModel(v)
			dev.Model = &tmp
		}
		if v := nics[i].MACAddress; v == "repeatable" {
			mac := repeatableMAC(vmID, i)
			dev.MAC = &mac
		} else if v != "" {
			mac, err := net.ParseMAC(v)
			if err != nil {
				return nil, &packersdk.MultiError{Errors: []error{err}}
			}
			dev.MAC = &mac
		}
		if v := nics[i].Bridge; v != "" {
			dev.Bridge = &v
		}
		if v := nics[i].VLANTag; v != "" {
			vLan, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return nil, &packersdk.MultiError{Errors: []error{err}}
			}
			tmp := proxmox.Vlan(vLan)
			dev.NativeVlan = &tmp
		}
		if v := nics[i].Firewall; v {
			dev.Firewall = &v
		}
		if v := nics[i].MTU; v > 0 {
			var mtu proxmox.QemuMTU
			if v == 1 {
				mtu.Inherit = true
			} else {
				mtu.Value = proxmox.MTU(v)
			}
			dev.MTU = &mtu
		}
		if v := nics[i].PacketQueues; v > 0 {
			tmp := proxmox.QemuNetworkQueue(v)
			dev.MultiQueue = &tmp
		}

		devs[proxmox.QemuNetworkInterfaceID(i)] = dev
	}
	return devs, nil
}

func generateProxmoxDisks(disks []diskConfig, isos []ISOsConfig, cloneSourceDisks []string) (*packersdk.MultiError, []string, *proxmox.QemuStorages) {
	ideDisks := proxmox.QemuIdeDisks{}
	sataDisks := proxmox.QemuSataDisks{}
	scsiDisks := proxmox.QemuScsiDisks{}
	virtIODisks := proxmox.QemuVirtIODisks{}
	qemuStorages := proxmox.QemuStorages{
		Ide:    &ideDisks,
		Sata:   &sataDisks,
		Scsi:   &scsiDisks,
		VirtIO: &virtIODisks,
	}

	ideCount := 0
	sataCount := 0
	scsiCount := 0
	virtIOCount := 0

	var errs *packersdk.MultiError
	var warnings []string

	// Versions up to 1.8 supported static assignment of ISOs to a bus index, however hard disks did not support static bus indexes.
	// For backwards compatibility handle statically mapped ISOs first (guarantee allocation) then allocate hard disks and remaining ISOs in free slots around them.

	// Map ISOs with a static index assignment
	if len(isos) > 0 {
		for idx := range isos {
			// if a static assignment has been defined
			if isos[idx].Index != "" {
				// IsoFile struct parses the ISO File and Storage Pool as separate fields.
				storage, file, ok := strings.Cut(isos[idx].ISOFile, ":iso/")
				if !ok {
					errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("iso_file %q does not match \"<storage>:iso/<ISO filename>\"", isos[idx].ISOFile))
					continue
				}

				// define QemuCdRom containing isoFile properties
				cdrom := &proxmox.QemuCdRom{
					Iso: &proxmox.IsoFile{
						File:    file,
						Storage: storage,
					},
				}

				switch isos[idx].Type {
				case "ide":
					dev := proxmox.QemuIdeStorage{
						CdRom: cdrom,
					}
					deviceIndex := fmt.Sprintf("ide%s", isos[idx].Index)
					log.Printf("Mapping static assigned ISO to %s", deviceIndex)
					if slices.Contains(cloneSourceDisks, deviceIndex) {
						// Backwards compatibility: statically assigned ISOs overwrote assignments of existing disks when using the clone builder
						// issue a warning so users are aware and can decide if they want to remap the ISO device
						warnings = append(warnings, fmt.Sprintf("an existing hard disk was found at %s on the clone source VM, overwriting with ISO configured for the same address", deviceIndex))
					}
					// We need reflection here as the storage objects are not exposed
					// as a slice, but as a series of named fields in the structure
					// that the APIs use.
					//
					// This means that assigning the disks in the order they're defined
					// in would result in a bunch of `switch` cases for the index, and
					// named field assignation for each.
					//
					// Example:
					// ```
					// switch ideCount {
					// case 0:
					//	dev.Disk_0 = dev
					// case 1:
					//	dev.Disk_1 = dev
					// [...]
					// }
					// ```
					//
					// Instead, we use reflection to address the fields algorithmically,
					// so we don't need to write this verbose code.
					reflect.
						// We need to get the pointer to the structure so we can
						// assign a value to the disk
						ValueOf(&ideDisks).Elem().
						// Get the field from its name, each disk's field has a
						// similar format 'Disk_%d'
						FieldByName(fmt.Sprintf("Disk_%s", isos[idx].Index)).
						// Assign dev to the Disk_%d field
						Set(reflect.ValueOf(&dev))
					isos[idx].AssignedDeviceIndex = deviceIndex
				case "sata":
					dev := proxmox.QemuSataStorage{
						CdRom: cdrom,
					}
					deviceIndex := fmt.Sprintf("sata%s", isos[idx].Index)
					log.Printf("Mapping static assigned ISO to %s", deviceIndex)
					if slices.Contains(cloneSourceDisks, deviceIndex) {
						warnings = append(warnings, fmt.Sprintf("an existing hard disk was found at %s on the clone source VM, overwriting with ISO configured for the same address", deviceIndex))
					}
					reflect.
						ValueOf(&sataDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%s", isos[idx].Index)).
						Set(reflect.ValueOf(&dev))
					isos[idx].AssignedDeviceIndex = deviceIndex
				case "scsi":
					dev := proxmox.QemuScsiStorage{
						CdRom: cdrom,
					}
					deviceIndex := fmt.Sprintf("scsi%s", isos[idx].Index)
					log.Printf("Mapping static assigned ISO to %s", deviceIndex)
					if slices.Contains(cloneSourceDisks, fmt.Sprintf("scsi%d", scsiCount)) {
						warnings = append(warnings, fmt.Sprintf("an existing hard disk was found at %s on the clone source VM, overwriting with ISO configured for the same address", deviceIndex))
					}
					reflect.
						ValueOf(&scsiDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%s", isos[idx].Index)).
						Set(reflect.ValueOf(&dev))
					isos[idx].AssignedDeviceIndex = deviceIndex
				}
			}
		}
	}

	// Map Hard Disks, the ones with a fixed index first so the others do not take their slots
	for _, idx := range indexedDisksFirst(disks) {
		tmpSize, _ := strconv.ParseInt(disks[idx].Size[:len(disks[idx].Size)-1], 10, 0)
		size := proxmox.QemuDiskSize(0)
		switch disks[idx].Size[len(disks[idx].Size)-1:] {
		case "T":
			size = proxmox.QemuDiskSize(tmpSize) * 1073741824
		case "G":
			size = proxmox.QemuDiskSize(tmpSize) * 1048576
		case "M":
			size = proxmox.QemuDiskSize(tmpSize) * 1024
		case "K":
			size = proxmox.QemuDiskSize(tmpSize)
		}
		backup := !disks[idx].ExcludeFromBackup
		replicate := !disks[idx].SkipReplication

		switch disks[idx].Type {
		case "ide":
			dev := proxmox.QemuIdeStorage{
				Disk: &proxmox.QemuIdeDisk{
					SizeInKibibytes: size,
					Storage:         disks[idx].StoragePool,
					AsyncIO:         proxmox.QemuDiskAsyncIO(disks[idx].AsyncIO),
					Cache:           proxmox.QemuDiskCache(disks[idx].CacheMode),
					Format:          proxmox.QemuDiskFormat(disks[idx].DiskFormat),
					Discard:         disks[idx].Discard,
					EmulateSSD:      disks[idx].SSD,
					Backup:          backup,
					Replicate:       replicate,
				},
			}
			if disks[idx].Index != "" {
				if err := setDiskSlot(&ideDisks, "ide", disks[idx].Index, &dev); err != nil {
					errs = packersdk.MultiErrorAppend(errs, err)
				}
				continue
			}
			for {
				log.Printf("Mapping Disk to ide%d", ideCount)
				// If IDE has too many devices attached pass an error then exit the loop
				if ideCount > 3 {
					errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("storage enumeration reached ide index %d, too many ide devices configured. Ensure total Disk and ISO ide assignments don't exceed 4 devices", ideCount))
					break
				}

				// If this ide device index isn't occupied by a disk on a clone builder source vm
				if !slices.Contains(cloneSourceDisks, fmt.Sprintf("ide%d", ideCount)) &&
					// or occupied by a statically mapped ISO
					reflect.
						ValueOf(&ideDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", ideCount)).
						IsNil() {
					reflect.
						ValueOf(&ideDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", ideCount)).
						Set(reflect.ValueOf(&dev))
					ideCount++
					break
				}
				// if the disk field is not empty (occupied by an ISO), try the next index
				log.Printf("ide%d occupied, trying next device index", ideCount)
				ideCount++
			}
		case "scsi":
			dev := proxmox.QemuScsiStorage{
				Disk: &proxmox.QemuScsiDisk{
					SizeInKibibytes: size,
					Storage:         disks[idx].StoragePool,
					AsyncIO:         proxmox.QemuDiskAsyncIO(disks[idx].AsyncIO),
					Cache:           proxmox.QemuDiskCache(disks[idx].CacheMode),
					Format:          proxmox.QemuDiskFormat(disks[idx].DiskFormat),
					Discard:         disks[idx].Discard,
					EmulateSSD:      disks[idx].SSD,
					IOThread:        disks[idx].IOThread,
					Backup:          backup,
					Replicate:       replicate,
					ReadOnly:        disks[idx].ReadOnly,
				},
			}
			if disks[idx].Index != "" {
				if err := setDiskSlot(&scsiDisks, "scsi", disks[idx].Index, &dev); err != nil {
					errs = packersdk.MultiErrorAppend(errs, err)
				}
				continue
			}
			for {
				log.Printf("Mapping Disk to scsi%d", scsiCount)
				if scsiCount > 30 {
					errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("storage enumeration reached scsi index %d, too many scsi devices configured. Ensure total disk and ISO scsi assignments don't exceed 31 devices", scsiCount))
					break
				}
				if !slices.Contains(cloneSourceDisks, fmt.Sprintf("scsi%d", scsiCount)) &&
					reflect.ValueOf(&scsiDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", scsiCount)).
						IsNil() {
					reflect.
						ValueOf(&scsiDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", scsiCount)).
						Set(reflect.ValueOf(&dev))
					scsiCount++
					break
				}
				log.Printf("scsi%d occupied, trying next device index", scsiCount)
				scsiCount++
			}
		case "sata":
			dev := proxmox.QemuSataStorage{
				Disk: &proxmox.QemuSataDisk{
					SizeInKibibytes: size,
					Storage:         disks[idx].StoragePool,
					AsyncIO:         proxmox.QemuDiskAsyncIO(disks[idx].AsyncIO),
					Cache:           proxmox.QemuDiskCache(disks[idx].CacheMode),
					Format:          proxmox.QemuDiskFormat(disks[idx].DiskFormat),
					Discard:         disks[idx].Discard,
					EmulateSSD:      disks[idx].SSD,
					Backup:          backup,
					Replicate:       replicate,
				},
			}
			if disks[idx].Index != "" {
				if err := setDiskSlot(&sataDisks, "sata", disks[idx].Index, &dev); err != nil {
					errs = packersdk.MultiErrorAppend(errs, err)
				}
				continue
			}
			for {
				if sataCount > 5 {
					errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("storage enumeration reached sata index %d, too many sata devices configured. Ensure total disk and ISO sata assignments don't exceed 6 devices", sataCount))
					break
				}
				log.Printf("Mapping Disk to sata%d", sataCount)
				if !slices.Contains(cloneSourceDisks, fmt.Sprintf("sata%d", sataCount)) &&
					reflect.ValueOf(&sataDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", sataCount)).
						IsNil() {
					reflect.
						ValueOf(&sataDisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", sataCount)).
						Set(reflect.ValueOf(&dev))
					sataCount++
					break
				}
				log.Printf("sata%d occupied, trying next device index", sataCount)
				sataCount++
			}
		case "virtio":
			dev := proxmox.QemuVirtIOStorage{
				Disk: &proxmox.QemuVirtIODisk{
					SizeInKibibytes: size,
					Storage:         disks[idx].StoragePool,
					AsyncIO:         proxmox.QemuDiskAsyncIO(disks[idx].AsyncIO),
					Cache:           proxmox.QemuDiskCache(disks[idx].CacheMode),
					Format:          proxmox.QemuDiskFormat(disks[idx].DiskFormat),
					Discard:         disks[idx].Discard,
					IOThread:        disks[idx].IOThread,
					Backup:          backup,
					Replicate:       replicate,
					ReadOnly:        disks[idx].ReadOnly,
				},
			}
			if disks[idx].Index != "" {
				if err := setDiskSlot(&virtIODisks, "virtio", disks[idx].Index, &dev); err != nil {
					errs = packersdk.MultiErrorAppend(errs, err)
				}
				continue
			}
			for {
				log.Printf("Mapping Disk to virtio%d", virtIOCount)
				if virtIOCount > 15 {
					errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("enumeration reached virtio index %d, too many virtio devices configured. Ensure total disk and ISO virtio assignments don't exceed 16 devices", virtIOCount))
					break
				}
				if !slices.Contains(cloneSourceDisks, fmt.Sprintf("virtio%d", virtIOCount)) &&
					reflect.ValueOf(&virtIODisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", virtIOCount)).
						IsNil() {
					reflect.
						ValueOf(&virtIODisks).Elem().
						FieldByName(fmt.Sprintf("Disk_%d", virtIOCount)).
						Set(reflect.ValueOf(&dev))
					virtIOCount++
					break
				}
				log.Printf("virtio%d occupied, trying next device index", virtIOCount)
				virtIOCount++
			}
		}
	}

	// Map ISOs without static mappings in remaining device indexes
	if len(isos) > 0 {
		for idx := range isos {
			// if a static assignment has not been defined
			if isos[idx].Index == "" {
				// IsoFile struct parses the ISO File and Storage Pool as separate fields.
				storage, file, ok := strings.Cut(isos[idx].ISOFile, ":iso/")
				if !ok {
					errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("iso_file %q does not match \"<storage>:iso/<ISO filename>\"", isos[idx].ISOFile))
					continue
				}

				// define QemuCdRom containing isoFile properties
				cdrom := &proxmox.QemuCdRom{
					Iso: &proxmox.IsoFile{
						File:    file,
						Storage: storage,
					},
				}

				switch isos[idx].Type {
				case "ide":
					dev := proxmox.QemuIdeStorage{
						CdRom: cdrom,
					}
					for {
						log.Printf("Mapping ISO to ide%d", ideCount)
						if ideCount > 3 {
							errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("storage enumeration reached ide index %d, too many ide devices configured. Ensure total Disk and ISO ide assignments don't exceed 4 devices", ideCount))
							break
						}
						if !slices.Contains(cloneSourceDisks, fmt.Sprintf("ide%d", ideCount)) &&
							reflect.ValueOf(&ideDisks).Elem().
								FieldByName(fmt.Sprintf("Disk_%d", ideCount)).
								IsNil() {
							reflect.
								ValueOf(&ideDisks).Elem().
								FieldByName(fmt.Sprintf("Disk_%d", ideCount)).
								Set(reflect.ValueOf(&dev))
							isos[idx].AssignedDeviceIndex = fmt.Sprintf("ide%d", ideCount)
							ideCount++
							break
						}
						log.Printf("ide%d occupied, trying next device index", ideCount)
						ideCount++
					}
				case "sata":
					dev := proxmox.QemuSataStorage{
						CdRom: cdrom,
					}
					for {
						if sataCount > 5 {
							errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("storage enumeration reached sata index %d, too many sata devices configured. Ensure total disk and ISO sata assignments don't exceed 6 devices", sataCount))
							break
						}
						log.Printf("Mapping ISO to sata%d", sataCount)
						if !slices.Contains(cloneSourceDisks, fmt.Sprintf("sata%d", sataCount)) &&
							reflect.ValueOf(&sataDisks).Elem().
								FieldByName(fmt.Sprintf("Disk_%d", sataCount)).
								IsNil() {
							reflect.
								ValueOf(&sataDisks).Elem().
								FieldByName(fmt.Sprintf("Disk_%d", sataCount)).
								Set(reflect.ValueOf(&dev))
							isos[idx].AssignedDeviceIndex = fmt.Sprintf("sata%d", sataCount)
							sataCount++
							break
						}
						log.Printf("sata%d occupied, trying next device index", sataCount)
						sataCount++
					}
				case "scsi":
					dev := proxmox.QemuScsiStorage{
						CdRom: cdrom,
					}
					for {
						log.Printf("Mapping ISO to scsi%d", scsiCount)
						if scsiCount > 30 {
							errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("storage enumeration reached scsi index %d, too many scsi devices configured. Ensure total disk and ISO scsi assignments don't exceed 31 devices", scsiCount))
							break
						}
						if !slices.Contains(cloneSourceDisks, fmt.Sprintf("scsi%d", scsiCount)) &&
							reflect.ValueOf(&scsiDisks).Elem().
								FieldByName(fmt.Sprintf("Disk_%d", scsiCount)).
								IsNil() {
							reflect.
								ValueOf(&scsiDisks).Elem().
								FieldByName(fmt.Sprintf("Disk_%d", scsiCount)).
								Set(reflect.ValueOf(&dev))
							isos[idx].AssignedDeviceIndex = fmt.Sprintf("scsi%d", scsiCount)
							scsiCount++
							break
						}
						log.Printf("scsi%d occupied, trying next device index", scsiCount)
						scsiCount++
					}
				}
			}
		}
	}

	return errs, warnings, &qemuStorages
}

// indexedDisksFirst returns the disk positions with the disks that have a fixed index first.
func indexedDisksFirst(disks []diskConfig) []int {
	order := make([]int, 0, len(disks))
	for i := range disks {
		if disks[i].Index != "" {
			order = append(order, i)
		}
	}
	for i := range disks {
		if disks[i].Index == "" {
			order = append(order, i)
		}
	}
	return order
}

// setDiskSlot puts a disk into the slot its index names. On a clone the slot may hold a disk of the source VM; the
// disk then replaces that slot's settings, which grows the inherited disk to the configured size.
func setDiskSlot(bus any, busType, index string, dev any) error {
	i, err := strconv.Atoi(index)
	if err != nil {
		return fmt.Errorf("disk index %q is not a number", index)
	}
	slot := reflect.ValueOf(bus).Elem().FieldByName(fmt.Sprintf("Disk_%d", i))
	if !slot.IsValid() {
		return fmt.Errorf("disk index %d is out of range for %s", i, busType)
	}
	if !slot.IsNil() {
		return fmt.Errorf("%s%d is assigned twice", busType, i)
	}
	slot.Set(reflect.ValueOf(dev))
	return nil
}

// repeatableMAC derives a MAC address from the VM ID and NIC index under the Linux vendor prefix 00:18:59, as
// proxmox-api-go did before it dropped "repeatable". It assumes fewer than 32 NICs per VM.
func repeatableMAC(vmID proxmox.GuestID, nicID int) net.HardwareAddr {
	pairing := int(vmID)<<5 | nicID
	return net.HardwareAddr{0x00, 0x18, 0x59, byte(pairing >> 16), byte(pairing >> 8), byte(pairing)}
}

func generateProxmoxPCIDeviceMap(devices []pciDeviceConfig) proxmox.QemuPciDevices {
	devs := make(proxmox.QemuPciDevices, len(devices))
	for i := range devices {
		if needsRawPCI(devices[i]) {
			continue
		}
		var deviceID *proxmox.PciDeviceID
		if v := devices[i].DeviceID; v != "" {
			deviceID = (*proxmox.PciDeviceID)(&v)
		}
		var subDeviceID *proxmox.PciSubDeviceID
		if v := devices[i].SubDeviceID; v != "" {
			subDeviceID = (*proxmox.PciSubDeviceID)(&v)
		}
		var vendorID *proxmox.PciVendorID
		if v := devices[i].VendorID; v != "" {
			vendorID = (*proxmox.PciVendorID)(&v)
		}
		var subVendorID *proxmox.PciSubVendorID
		if v := devices[i].SubVendorID; v != "" {
			subVendorID = (*proxmox.PciSubVendorID)(&v)
		}
		romBar := !devices[i].HideROMBAR
		primaryGPU := devices[i].XVGA
		pCIE := devices[i].PCIe

		if v := devices[i].Host; v != "" {
			vv := proxmox.PciID(v)
			devs[proxmox.QemuPciID(i)] = proxmox.QemuPci{
				Raw: &proxmox.QemuPciRaw{
					DeviceID:    deviceID,
					ID:          &vv,
					PCIe:        &pCIE,
					PrimaryGPU:  &primaryGPU,
					ROMbar:      &romBar,
					SubDeviceID: subDeviceID,
					SubVendorID: subVendorID,
					VendorID:    vendorID}}
			continue
		}
		if v := devices[i].Mapping; v != "" {
			vv := proxmox.ResourceMappingPciID(v)
			devs[proxmox.QemuPciID(i)] = proxmox.QemuPci{
				Mapping: &proxmox.QemuPciMapping{
					DeviceID:    deviceID,
					ID:          &vv,
					PCIe:        &pCIE,
					PrimaryGPU:  &primaryGPU,
					ROMbar:      &romBar,
					SubDeviceID: subDeviceID,
					SubVendorID: subVendorID,
					VendorID:    vendorID}}
			continue
		}
	}
	return devs
}

// cpuModel returns the CPU model of a cpu_type. proxmox-api-go knows only some CPU flags and none of the other cpu
// options, so a cpu_type with options is written as raw config after the VM is created.
func cpuModel(cpuType string) string {
	model, _, _ := strings.Cut(cpuType, ",")
	return model
}

// needsRawPCI reports whether a device uses options proxmox-api-go cannot model yet (Telmate/proxmox-api-go#526).
func needsRawPCI(d pciDeviceConfig) bool {
	return d.MDEV != "" || d.ROMFile != "" || d.LegacyIGD
}

// generateRawPCIDevices builds the hostpciN config lines for the devices needsRawPCI selects, in the format the
// earlier proxmox-api-go sent, so those options keep working.
func generateRawPCIDevices(devices []pciDeviceConfig) map[string]interface{} {
	raw := make(map[string]interface{})
	for i, d := range devices {
		if !needsRawPCI(d) {
			continue
		}
		var opts []string
		add := func(key, value string) {
			if value != "" {
				opts = append(opts, key+"="+value)
			}
		}
		add("host", d.Host)
		add("mapping", d.Mapping)
		add("device-id", d.DeviceID)
		add("mdev", d.MDEV)
		add("romfile", d.ROMFile)
		add("sub-device-id", d.SubDeviceID)
		add("sub-vendor-id", d.SubVendorID)
		add("vendor-id", d.VendorID)
		opts = append(opts,
			"pcie="+boolToFlag(d.PCIe),
			"rombar="+boolToFlag(!d.HideROMBAR),
			"x-vga="+boolToFlag(d.XVGA),
			"legacy-igd="+boolToFlag(d.LegacyIGD))
		raw[fmt.Sprintf("hostpci%d", i)] = strings.Join(opts, ",")
	}
	return raw
}

func boolToFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func generateProxmoxSerials(serials []string) proxmox.SerialInterfaces {
	devs := make(proxmox.SerialInterfaces)
	for idx, serial := range serials {
		switch serial {
		case "socket":
			devs[proxmox.SerialID(idx)] = proxmox.SerialInterface{
				Socket: true,
			}
		default:
			devs[proxmox.SerialID(idx)] = proxmox.SerialInterface{
				Path: proxmox.SerialPath(serial),
			}
		}
	}
	return devs
}

func generateProxmoxRng0(rng0 rng0Config) *proxmox.VirtIoRNG {
	if rng0.Source == "" {
		return nil
	}
	var source proxmox.EntropySource
	err := source.Parse(rng0.Source)
	if err != nil {
		return nil
	}

	dev := proxmox.VirtIoRNG{
		Source: &source}

	if rng0.MaxBytes >= 0 {
		dev.Limit = new(uint(rng0.MaxBytes))
	}
	if rng0.Period > 0 {
		dev.Period = new(time.Duration(rng0.Period) * time.Millisecond)
	}
	return &dev
}

func generateProxmoxVga(vga vgaConfig) proxmox.QemuDevice {
	dev := make(proxmox.QemuDevice)
	setDeviceParamIfDefined(dev, "type", vga.Type)

	if vga.Memory > 0 {
		dev["memory"] = vga.Memory
	}
	return dev
}

func generateProxmoxEfi(efi efiConfig) *proxmox.EfiDisk {
	if efi.EFIStoragePool == "" {
		return nil
	}

	dev := proxmox.EfiDisk{
		PreEnrolledKeys: new(efi.PreEnrolledKeys),
		Storage:         new(proxmox.StorageName(efi.EFIStoragePool)),
	}

	switch efi.EFIType {
	case "2m":
		dev.Type = new(proxmox.EfiDiskType2M)
	case "4m":
		dev.Type = new(proxmox.EfiDiskType4M)
	}
	if efi.EFIFormat != "" {
		dev.Format = new(proxmox.QemuDiskFormat(efi.EFIFormat))
	}
	return &dev
}

func generateProxmoxTpm(tpm tpmConfig) *proxmox.TpmState {
	// If no TPM config is presented, don't return a TpmState device
	if tpm == (tpmConfig{}) {
		return nil
	}

	dev := proxmox.TpmState{
		Storage: tpm.TPMStoragePool,
		Version: (*proxmox.TpmVersion)(&tpm.Version),
	}
	return &dev
}

func setDeviceParamIfDefined(dev proxmox.QemuDevice, key, value string) {
	// Empty string is considered as not defined
	if value != "" {
		dev[key] = value
	}
}

type startedVMCleaner interface {
	StopVm(context.Context, *proxmox.VmRef) (string, error)
	DeleteVm(context.Context, *proxmox.VmRef) (string, error)
}

var _ startedVMCleaner = &proxmox.Client{}

func (s *stepStartVM) Cleanup(state multistep.StateBag) {
	vmRefUntyped, ok := state.GetOk("vmRef")
	// If not ok, we probably errored out before creating the VM
	if !ok {
		return
	}
	vmRef := vmRefUntyped.(*proxmox.VmRef)

	// The vmRef will actually refer to the created template if everything
	// finished successfully, so in that case we shouldn't cleanup
	if _, ok := state.GetOk("success"); ok {
		return
	}

	client := state.Get("proxmoxClient").(startedVMCleaner)
	ui := state.Get("ui").(packersdk.Ui)

	// Destroy the server we just created
	ui.Say("Stopping VM")
	_, err := client.StopVm(context.Background(), vmRef)
	if err != nil {
		ui.Error(fmt.Sprintf("Error stopping VM. Please stop and delete it manually: %s", err))
		return
	}

	ui.Say("Deleting VM")
	_, err = client.DeleteVm(context.Background(), vmRef)
	if err != nil {
		ui.Error(fmt.Sprintf("Error deleting VM. Please delete it manually: %s", err))
		return
	}
}
