package detect

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/analogj/scrutiny/collector/pkg/models"
	"github.com/stretchr/testify/require"
)

func TestDiscoverSSDs(t *testing.T) {
	sysDir, devDir := t.TempDir(), t.TempDir()
	for _, disk := range []struct {
		name       string
		rotational string
		physical   bool
	}{
		{"sda", "1\n", true},
		{"sdb", "0\n", true},
		{"sdc", "unknown\n", true},
		{"sdd", "0\n", false},
		{"nvme0n1", "0\n", true},
	} {
		blockDir := filepath.Join(sysDir, "block", disk.name)
		require.NoError(t, os.MkdirAll(filepath.Join(blockDir, "queue"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(blockDir, "queue", "rotational"), []byte(disk.rotational), 0644))
		if disk.physical {
			require.NoError(t, os.Mkdir(filepath.Join(blockDir, "device"), 0755))
		}
		require.NoError(t, os.WriteFile(filepath.Join(devDir, disk.name), nil, 0644))
	}
	nvme := filepath.Join(devDir, "nvme0")
	require.NoError(t, os.MkdirAll(filepath.Join(sysDir, "class", "nvme", "nvme0"), 0755))
	require.NoError(t, os.WriteFile(nvme, nil, 0644))
	alias := filepath.Join(devDir, "ssd-by-id")
	require.NoError(t, os.Symlink(filepath.Join(devDir, "sdb"), alias))

	ssds, err := discoverSSDs(sysDir, devDir)
	require.NoError(t, err)
	require.ElementsMatch(t, []models.ScanDevice{{Name: nvme, Type: "nvme"}, {Name: filepath.Join(devDir, "sdb")}}, ssds.scan.Devices)
	require.True(t, ssds.contains(alias, "sat,12"))
	require.True(t, ssds.contains(filepath.Join(devDir, "nvme0n1"), "nvme"))
	require.False(t, ssds.contains(filepath.Join(devDir, "sda"), "sat"))
	require.False(t, ssds.contains(alias, "megaraid,0"))
}
