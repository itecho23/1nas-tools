package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageVolumesFiltersAndRanks(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"volume1", "volume1/@docker", "boot", "run", "srv/media"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, root, "proc/1/mounts", ""+
		"/dev/md0 / ext4 rw 0 0\n"+
		"/dev/md2 /volume1 btrfs rw 0 0\n"+
		"/dev/md2 /volume1/@docker btrfs rw 0 0\n"+
		"/dev/sda1 /boot vfat rw 0 0\n"+
		"tmpfs /run tmpfs rw 0 0\n"+
		"overlay /var/lib/docker/overlay2/x/merged overlay rw 0 0\n"+
		"/dev/md0 /srv/media ext4 rw 0 0\n")

	volumes := StorageVolumes(root)
	if len(volumes) != 2 {
		t.Fatalf("volumes = %+v", volumes)
	}
	if volumes[0].Path != "/volume1" || !volumes[0].Preferred || volumes[0].FSType != "btrfs" {
		t.Fatalf("first volume = %+v", volumes[0])
	}
	// /srv/media and / share /dev/md0; the dedicated mount ranks above the root
	// filesystem, so only it is kept.
	if volumes[1].Path != "/srv/media" {
		t.Fatalf("second volume = %+v", volumes[1])
	}
	for _, volume := range volumes {
		if !volume.Writable || volume.TotalBytes == 0 {
			t.Fatalf("volume stats = %+v", volume)
		}
	}
}

func TestStorageVolumesTranslatesContainerMounts(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "mnt/user"), 0o755); err != nil {
		t.Fatal(err)
	}
	// No proc/1/mounts: fall back to the panel's own table, where host paths
	// appear below the host root.
	writeFixture(t, root, "proc/mounts", ""+
		"/dev/sdb1 "+filepath.Join(root, "mnt/user")+" xfs ro 0 0\n"+
		"/dev/sdc1 /data ext4 rw 0 0\n")

	volumes := StorageVolumes(root)
	if len(volumes) != 1 || volumes[0].Path != "/mnt/user" || !volumes[0].Preferred {
		t.Fatalf("volumes = %+v", volumes)
	}
}
