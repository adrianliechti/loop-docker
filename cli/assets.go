package cli

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/roomette"
)

// The guest's root file system is Alpine with BuildKit, crun and tini.
// internal/guest/build.sh builds it with Docker from the Dockerfile there.
//
//go:embed assets/guest.erofs
var guestImage string

func embeddedDisk(data string) roomette.Disk {
	image := strings.NewReader(data)
	return roomette.Disk{Image: image, Size: (image.Size() + 511) &^ 511}
}

// The first disk is the read-only root file system for both builds and runs.
func (disks *guestDisks) boot() ([]byte, error) {
	kernelPath := os.Getenv("ROOMETTE_KERNEL")
	if checkout := os.Getenv("ROOMETTE_DIR"); kernelPath == "" && checkout != "" {
		kernelPath = filepath.Join(checkout, "bundle", "roomette.wasm")
	}
	kernel, err := roomette.KernelBytes(kernelPath)
	if err != nil {
		return nil, err
	}
	if distro := os.Getenv("ROOMETTE_DISTRO"); distro == "" {
		*disks = append(*disks, embeddedDisk(guestImage))
	} else if err := disks.open(distro, true, 0); err != nil {
		return nil, err
	}
	return kernel, nil
}
