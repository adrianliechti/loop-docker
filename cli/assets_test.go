package cli

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

//go:embed assets/guest.erofs.sha256
var guestImageSum string

// The kernel's /init accepts the embedded image as its root: an EROFS volume
// labelled kwroot, served read-only from the executable. It is the image
// whose checksum the build recorded.
func TestEmbeddedGuestImage(t *testing.T) {
	pin := strings.Fields(guestImageSum)
	if len(pin) != 2 || pin[1] != "guest.erofs" {
		t.Fatalf("assets/guest.erofs.sha256 is %q, want the SHA-256 of guest.erofs", guestImageSum)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(guestImage))); got != pin[0] {
		t.Fatalf("assets/guest.erofs SHA-256 is %s, want %s: run internal/guest/build.sh", got, pin[0])
	}
	t.Setenv("ROOMETTE_DIR", "")
	t.Setenv("ROOMETTE_KERNEL", "")
	t.Setenv("ROOMETTE_DISTRO", "")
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
	t.Setenv("ROOMETTE_DIR", "")
	t.Setenv("ROOMETTE_KERNEL", "")
	path := filepath.Join(dir, "guest.erofs")
	if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROOMETTE_DISTRO", path)
	var disks guestDisks
	defer disks.close()
	if _, err := disks.boot(); err != nil {
		t.Fatal(err)
	}
	if d := disks[0]; d.File == nil || d.File.Name() != path || !d.ReadOnly || d.Image != nil {
		t.Fatal("expected a read-only file-backed override")
	}
}

func TestRoometteCheckout(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bundle"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle", "roomette.wasm"), []byte("checkout"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROOMETTE_DIR", dir)
	t.Setenv("ROOMETTE_KERNEL", "")
	t.Setenv("ROOMETTE_DISTRO", "")
	var disks guestDisks
	defer disks.close()
	kernel, err := disks.boot()
	if err != nil || string(kernel) != "checkout" {
		t.Fatalf("expected kernel from Roomette checkout, got %d bytes and error %v", len(kernel), err)
	}
}
