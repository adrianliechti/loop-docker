package cli

import (
	"os"

	"golang.org/x/sys/windows"
)

func sizeSparseDisk(f *os.File, size int64) error {
	var bytesReturned uint32
	if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE,
		nil, 0, nil, 0, &bytesReturned, nil); err != nil {
		return err
	}
	return f.Truncate(size)
}
