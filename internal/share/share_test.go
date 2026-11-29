package share

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugelgupf/p9/linux"
	"github.com/hugelgupf/p9/p9"
)

func TestFileExport(t *testing.T) {
	source := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(source, []byte("value"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(source, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root, _ := s.Attach()
	if _, _, err = root.Walk([]string{".."}); err == nil {
		t.Fatal("walked above the export")
	}
	if _, _, err = root.Walk([]string{"config"}); err == nil {
		t.Fatal("export exposed host parent")
	}
	_, f, err := root.Walk([]string{"file"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.Open(p9.ReadWrite); !errors.Is(err, linux.EROFS) {
		t.Fatalf("rw open: %v", err)
	}
	if err = f.SetAttr(p9.SetAttrMask{Size: true}, p9.SetAttr{}); !errors.Is(err, linux.EROFS) {
		t.Fatalf("truncate: %v", err)
	}
	if _, _, err = f.Open(p9.ReadOnly); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(source, []byte("fresh"), 0600); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 5)
	if _, err = f.ReadAt(b, 0); err != nil || string(b) != "fresh" {
		t.Fatalf("live read: %q (%v)", b, err)
	}
}

func TestDirectoryExport(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "share")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "private"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root, _ := s.Attach()
	f, id, _, err := root.Create("temp", p9.ReadWrite, 0644, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("changed"), 0); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err = root.RenameAt("temp", root, "result"); err != nil {
		t.Fatal(err)
	}
	ids, _, err := root.Walk([]string{"result"})
	if err != nil || ids[0] != id {
		t.Fatalf("renamed identity: %v (%v)", ids, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "result"))
	if err != nil || string(b) != "changed" {
		t.Fatalf("live write: %q (%v)", b, err)
	}
	if err = os.Symlink("..", filepath.Join(dir, "outside")); err != nil {
		t.Skipf("creating symlink: %v", err)
	}
	if _, _, err = root.Walk([]string{"outside", "private"}); err == nil {
		t.Fatal("walk escaped the export through a symlink")
	}
}

// The guest sets the owners of files, which on the host all stay with the
// user who runs it.
func TestOwners(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root, _ := s.Attach()
	owner := func(root p9.File, names ...string) [2]uint32 {
		t.Helper()
		_, f, err := root.Walk(names)
		if err != nil {
			t.Fatal(err)
		}
		_, mask, attr, err := f.GetAttr(p9.AttrMaskAll)
		if err != nil || !mask.UID || !mask.GID {
			t.Fatalf("attributes of %v: %v", names, err)
		}
		return [2]uint32{uint32(attr.UID), uint32(attr.GID)}
	}
	if _, err := root.Mkdir("before", 0755, p9.NoUID, 0); err != nil {
		t.Fatal(err)
	}
	// As a database image does: take the directory, then write to it as
	// the user that owns it now.
	if err := root.SetAttr(p9.SetAttrMask{UID: true}, p9.SetAttr{UID: 70}); err != nil {
		t.Fatalf("chown: %v", err)
	}
	if _, err := root.Mkdir("base", 0700, p9.NoUID, 70); err != nil {
		t.Fatal(err)
	}
	_, base, _ := root.Walk([]string{"base"})
	f, _, _, err := base.Create("version", p9.ReadWrite, 0600, p9.NoUID, 70)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := base.Symlink("version", "current", p9.NoUID, p9.NoGID); err != nil {
		t.Skipf("creating symlink: %v", err)
	}
	for name, want := range map[string][2]uint32{"": {70, 0}, "before": {0, 0}, "base": {70, 70}, "base/version": {70, 70}, "base/current": {70, 70}} {
		var names []string
		if name != "" {
			names = strings.Split(name, "/")
		}
		if got := owner(root, names...); got != want {
			t.Errorf("owner of %q: %v, want %v", name, got, want)
		}
	}
	// An owner moves with its file and goes with it.
	_, version, _ := base.Walk([]string{"version"})
	if err := version.SetAttr(p9.SetAttrMask{UID: true, GID: true}, p9.SetAttr{UID: 1000, GID: 100}); err != nil {
		t.Fatal(err)
	}
	if err := root.RenameAt("base", root, "data"); err != nil {
		t.Fatal(err)
	}
	if got := owner(root, "data", "version"); got != [2]uint32{1000, 100} {
		t.Fatalf("owner after a rename: %v", got)
	}
	// Another container that mounts the directory sees the same owners.
	again, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	second, _ := again.Attach()
	if got := owner(second, "data"); got != [2]uint32{70, 70} {
		t.Fatalf("owner in a second share: %v", got)
	}
	if err := second.SetAttr(p9.SetAttrMask{UID: true}, p9.SetAttr{}); !errors.Is(err, linux.EROFS) {
		t.Fatalf("chown in a read-only share: %v", err)
	}
	_, data, _ := root.Walk([]string{"data"})
	if err := data.UnlinkAt("version", 0); err != nil {
		t.Fatal(err)
	}
	f, _, _, err = data.Create("version", p9.ReadWrite, 0600, p9.NoUID, p9.NoGID)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := owner(root, "data", "version"); got != [2]uint32{70, 70} {
		t.Fatalf("owner of a file that replaces another: %v", got)
	}
	// On the host nothing changed hands.
	if info, err := os.Stat(filepath.Join(dir, "data", "version")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("file on the host: %v, %v", info, err)
	}
}
