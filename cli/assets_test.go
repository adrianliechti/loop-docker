package cli

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// The kernel's /init accepts the embedded image as its root: an EROFS volume
// labelled kwroot, served read-only from the executable.
func TestEmbeddedGuestImage(t *testing.T) {
	t.Setenv("UNKERNEL_DIR", "")
	t.Setenv("UNKERNEL_KERNEL", "")
	t.Setenv("UNKERNEL_DISTRO", "")
	var disks guestDisks
	defer disks.close()
	if _, err := disks.boot(); err != nil {
		t.Fatal(err)
	}
	d := disks[0]
	if d.Image == nil || d.File != nil {
		t.Fatal("expected an embedded read-only disk")
	}
	if d.Size != int64(len(guestImage)) || d.Size%512 != 0 {
		t.Fatalf("invalid disk size %d for %d bytes", d.Size, len(guestImage))
	}
	// The superblock is at offset 1024 and holds the volume label at 64.
	sb := make([]byte, 80)
	if _, err := d.Image.ReadAt(sb, 1024); err != nil {
		t.Fatal(err)
	}
	if magic := binary.LittleEndian.Uint32(sb); magic != 0xe0f5e1e2 {
		t.Fatalf("not an EROFS image: magic %#x", magic)
	}
	if label := string(bytes.TrimRight(sb[64:80], "\x00")); label != "kwroot" {
		t.Fatalf("volume label is %q, want kwroot", label)
	}
}

func TestGuestDiskOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("UNKERNEL_DIR", "")
	t.Setenv("UNKERNEL_KERNEL", "")
	path := filepath.Join(dir, "guest.erofs")
	if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UNKERNEL_DISTRO", path)
	var disks guestDisks
	defer disks.close()
	if _, err := disks.boot(); err != nil {
		t.Fatal(err)
	}
	if d := disks[0]; d.File == nil || d.File.Name() != path || !d.ReadOnly || d.Image != nil {
		t.Fatal("expected a read-only file-backed override")
	}
}
