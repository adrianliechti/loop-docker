package cli

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/go-unkernel"
)

// The guest's root file system is Alpine with BuildKit, its AMD64 emulator
// and crun. internal/guest/build.sh builds it.
//
//go:embed assets/guest.erofs
var guestImage string

func embeddedDisk(data string) unkernel.Disk {
	image := strings.NewReader(data)
	return unkernel.Disk{Image: image, Size: (image.Size() + 511) &^ 511}
}

// The first disk is the read-only root file system for both builds and runs.
func (disks *guestDisks) boot() ([]byte, error) {
	kernelPath := os.Getenv("UNKERNEL_KERNEL")
	if checkout := os.Getenv("UNKERNEL_DIR"); kernelPath == "" && checkout != "" {
		kernelPath = filepath.Join(checkout, "js", "unkernel.wasm")
	}
	kernel, err := unkernel.KernelBytes(kernelPath)
	if err != nil {
		return nil, err
	}
	if distro := os.Getenv("UNKERNEL_DISTRO"); distro == "" {
		*disks = append(*disks, embeddedDisk(guestImage))
	} else if err := disks.open(distro, true, 0); err != nil {
		return nil, err
	}
	return kernel, nil
}
