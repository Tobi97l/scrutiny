package detect

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/analogj/scrutiny/collector/pkg/models"
)

func (d *Detect) scanSelectedDevices() ([]models.Device, error) {
	if d.DeviceSelection == "" {
		return d.SmartctlScan()
	}

	ssds, err := discoverSSDs("/sys", "/dev")
	if err != nil {
		if d.DeviceSelection == "ssd" {
			// An unrestricted scan here could wake drives outside the HDD schedule.
			return nil, err
		}
		d.Logger.WithError(err).Warn("Cannot classify SSDs; using the normal scan during the HDD collection")
		return d.SmartctlScan()
	}

	if d.DeviceSelection == "ssd" {
		devices := d.TransformDetectedDevices(ssds.scan)
		// Device overrides can add paths that were absent from the source list.
		return slices.DeleteFunc(devices, func(device models.Device) bool {
			return !ssds.contains(DeviceFullPath(device.DeviceName), device.DeviceType)
		}), nil
	}

	devices, err := d.SmartctlScan()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(devices, func(device models.Device) bool {
		return ssds.contains(DeviceFullPath(device.DeviceName), device.DeviceType)
	}), nil
}

type ssdDevices struct {
	scan  models.Scan
	paths map[string]bool
}

// discoverSSDs reads kernel metadata without opening the drives or invoking smartctl.
func discoverSSDs(sysDir, devDir string) (ssdDevices, error) {
	ssds := ssdDevices{paths: make(map[string]bool)}
	blockDir := filepath.Join(sysDir, "block")
	blockEntries, err := os.ReadDir(blockDir)
	if err != nil {
		return ssdDevices{}, fmt.Errorf("read Linux block devices: %w", err)
	}

	controllers, err := os.ReadDir(filepath.Join(sysDir, "class", "nvme"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ssdDevices{}, fmt.Errorf("read Linux NVMe controllers: %w", err)
	}
	for _, entry := range controllers {
		path := filepath.Join(devDir, entry.Name())
		if _, err := os.Stat(path); err == nil {
			ssds.paths[path] = true
			ssds.scan.Devices = append(ssds.scan.Devices, models.ScanDevice{Name: path, Type: "nvme"})
		}
	}

	for _, entry := range blockEntries {
		name := entry.Name()
		namespace := strings.HasPrefix(name, "nvme")
		if !namespace && !strings.HasPrefix(name, "sd") && !strings.HasPrefix(name, "hd") {
			continue
		}
		path := filepath.Join(devDir, name)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		blockPath := filepath.Join(blockDir, name)
		rotational, err := os.ReadFile(filepath.Join(blockPath, "queue", "rotational"))
		if err != nil || strings.TrimSpace(string(rotational)) != "0" {
			continue
		}
		if namespace {
			// An explicit namespace alias can be selected. Automatic discovery uses controllers,
			// the same paths smartctl --scan uses.
			ssds.paths[path] = true
			continue
		}
		if _, err := os.Stat(filepath.Join(blockPath, "device")); err == nil {
			ssds.paths[path] = true
			ssds.scan.Devices = append(ssds.scan.Devices, models.ScanDevice{Name: path})
		}
	}
	return ssds, nil
}

func (ssds ssdDevices) contains(path, deviceType string) bool {
	// Controller passthrough can target a different physical disk behind this path.
	baseType, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(deviceType)), ",")
	switch baseType {
	case "", "auto", "ata", "scsi", "sat", "nvme":
		return ssds.paths[resolveDeviceFile(path)]
	default:
		return false
	}
}
