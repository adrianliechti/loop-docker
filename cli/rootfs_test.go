package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/v1/random"
)

// A flattened image is written once and reused, and only the ones used last
// are kept.
func TestFlatRootfs(t *testing.T) {
	state := t.TempDir()
	img, err := random.Image(1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	path, err := flatRootfs(state, img)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("flattened image: %v", err)
	}
	// A second run finds the file as the first one left it.
	if err := os.WriteFile(path, []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	again, err := flatRootfs(state, img)
	if err != nil || again != path {
		t.Fatalf("second run: %q, %v", again, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "kept" {
		t.Fatalf("the image was flattened again: %q", got)
	}

	// Older images than the ones kept go, and so does what an interrupted
	// run left behind, but not what a run may still be writing.
	dir := filepath.Dir(path)
	old := time.Now().Add(-48 * time.Hour)
	for i := range rootfsCacheEntries + 3 {
		name := filepath.Join(dir, fmt.Sprintf("%064d.tar", i))
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
		used := old.Add(time.Duration(i) * time.Minute)
		os.Chtimes(name, used, used)
	}
	stale, writing := filepath.Join(dir, ".timmy-stale"), filepath.Join(dir, ".timmy-writing")
	os.WriteFile(stale, nil, 0600)
	os.WriteFile(writing, nil, 0600)
	os.Chtimes(stale, old, old)
	if _, err := flatRootfs(state, img); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tar"))
	if len(left) != rootfsCacheEntries {
		t.Fatalf("%d flattened images are kept, want %d", len(left), rootfsCacheEntries)
	}
	for _, name := range []string{path, filepath.Join(dir, fmt.Sprintf("%064d.tar", rootfsCacheEntries+2)), writing} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("removed %s", filepath.Base(name))
		}
	}
	for _, name := range []string{filepath.Join(dir, fmt.Sprintf("%064d.tar", 0)), stale} {
		if _, err := os.Stat(name); err == nil {
			t.Errorf("kept %s", filepath.Base(name))
		}
	}
}
