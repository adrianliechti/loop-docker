package share

import (
	"errors"
	"os"
	"path/filepath"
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
