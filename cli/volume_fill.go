package cli

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// fillVolume gives an empty named volume the files that the image has at
// target, as Docker does when it mounts one. archive is the image's file
// system, and own records the owner of a file of the volume as a container
// would see it. Two containers that mount the volume at once fill it once.
func fillVolume(ctx context.Context, dir, name, archive, target string, own func(name string, uid, gid int)) error {
	locks := filepath.Join(dir, ".fill")
	if err := os.MkdirAll(locks, 0755); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(locks, name))
	if _, err := lock.TryLockContext(ctx, 50*time.Millisecond); err != nil {
		return err
	}
	defer lock.Close()
	root, err := os.OpenRoot(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := d.ReadDir(1)
	d.Close()
	if len(entries) > 0 || (err != nil && !errors.Is(err, io.EOF)) {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	return copyImageDir(f, target, root, own)
}

// imageEntryName is the name of an entry of an image's file system,
// relative to its root and with slashes, or "" for the root.
func imageEntryName(name string) string {
	return strings.TrimPrefix(path.Clean("/"+name), "/")
}

// resolveImagePath follows the symbolic links of an image's file system in
// target, as the container would, and returns the directory that it names
// relative to the root. It reports false for a loop.
func resolveImagePath(links map[string]string, target string) (string, bool) {
	parts := strings.Split(target, "/")
	resolved := ""
	for hops := 0; len(parts) > 0; {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if resolved = path.Dir(resolved); resolved == "." {
				resolved = ""
			}
			continue
		}
		next := path.Join(resolved, part)
		link, ok := links[next]
		if !ok {
			resolved = next
			continue
		}
		if hops++; hops > 40 {
			return "", false
		}
		if path.IsAbs(link) {
			resolved = ""
		}
		parts = append(strings.Split(link, "/"), parts...)
	}
	return resolved, true
}

// copyImageDir copies the directory of the image's file system at target,
// read from its tar archive, into dst. The archive is read twice: first for
// the symbolic links that target may go through, then for the files. The
// root of dst takes the mode and the owner of the directory, as in Docker.
// Devices and other special files are left out.
func copyImageDir(archive io.ReadSeeker, target string, dst *os.Root, own func(name string, uid, gid int)) error {
	links := map[string]string{}
	tr := tar.NewReader(archive)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeSymlink {
			links[imageEntryName(h.Name)] = h.Linkname
		}
	}
	source, ok := resolveImagePath(links, target)
	if !ok {
		return fmt.Errorf("too many symbolic links in %s", target)
	}
	if source == "" {
		return nil // Not the whole file system.
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// A directory gets its mode and times once what it holds is there.
	type dirInfo struct {
		name string
		mode fs.FileMode
		time time.Time
	}
	var dirs []dirInfo
	tr = tar.NewReader(archive)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := imageEntryName(h.Name)
		rel, under := strings.CutPrefix(name, source+"/")
		if name == source {
			rel, under = ".", true
		}
		if !under {
			continue
		}
		if rel == "." && h.Typeflag != tar.TypeDir {
			return nil // Docker only fills a volume from a directory.
		}
		local := filepath.FromSlash(rel)
		mode := h.FileInfo().Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
		if parent := filepath.Dir(local); parent != "." && h.Typeflag != tar.TypeDir {
			if err := dst.MkdirAll(parent, 0700); err != nil {
				return err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if rel != "." {
				if err := dst.MkdirAll(local, 0700); err != nil {
					return err
				}
			}
			dirs = append(dirs, dirInfo{local, mode, h.ModTime})
		case tar.TypeReg:
			f, err := dst.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err == nil {
				err = dst.Chmod(local, mode)
			}
			if err == nil {
				err = dst.Chtimes(local, h.ModTime, h.ModTime)
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := dst.Symlink(h.Linkname, local); err != nil {
				return err
			}
		case tar.TypeLink:
			// Only a link to a file that is copied as well.
			old, linked := strings.CutPrefix(imageEntryName(h.Linkname), source+"/")
			if !linked {
				continue
			}
			if err := dst.Link(filepath.FromSlash(old), local); err != nil {
				return err
			}
		default:
			continue
		}
		if h.Uid != 0 || h.Gid != 0 {
			own(rel, h.Uid, h.Gid)
		}
	}
	// The owner keeps the right to write to a directory: the share writes as
	// the user who runs timmy, for whom root's override does not hold.
	for i := len(dirs) - 1; i >= 0; i-- {
		d := dirs[i]
		if err := dst.Chmod(d.name, d.mode|0200); err != nil {
			return err
		}
		if err := dst.Chtimes(d.name, d.time, d.time); err != nil {
			return err
		}
	}
	return nil
}
