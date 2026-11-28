package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/klauspost/compress/zstd"
)

func selectImages(entries []v1.Descriptor, names []string) ([]v1.Descriptor, error) {
	var selected []v1.Descriptor
	seen := map[string]bool{}
	for _, raw := range names {
		ref, err := localReference(raw)
		if err != nil {
			return nil, err
		}
		var matches []v1.Descriptor
		if !imageID.MatchString(raw) {
			n, err := reference.ParseNormalizedNamed(raw)
			if err != nil {
				return nil, err
			}
			if reference.IsNameOnly(n) {
				for _, d := range entries {
					if strings.HasPrefix(d.Annotations[imageName], n.Name()+":") {
						matches = append(matches, d)
					}
				}
			}
		}
		if len(matches) == 0 {
			d, err := findImage(entries, ref)
			if err != nil {
				return nil, err
			}
			matches = append(matches, d)
		}
		for _, d := range matches {
			key := d.Digest.String() + " " + d.Annotations[imageName]
			if !seen[key] {
				selected = append(selected, d)
				seen[key] = true
			}
		}
	}
	return selected, nil
}

func blobName(h v1.Hash) string { return path.Join("blobs", h.Algorithm, h.Hex) }

// A registry index can describe more platforms than were pulled. Copy its
// original bytes and every available manifest, requiring all layers of each
// included image. This preserves pinned references across offline transfers.
type archiveGraph struct {
	src, dst string
	verify   bool
	copied   map[v1.Hash]bool
	images   map[v1.Hash]tarball.Descriptor
}

func (g *archiveGraph) blob(d v1.Descriptor) error {
	if g.copied[d.Digest] {
		return nil
	}
	rel := filepath.FromSlash(blobName(d.Digest))
	src, dst := filepath.Join(g.src, rel), filepath.Join(g.dst, rel)
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != d.Size {
		return fmt.Errorf("invalid blob %s (expected %d bytes)", d.Digest, d.Size)
	}
	if g.verify {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		hash, _, err := v1.SHA256(f)
		f.Close()
		if err != nil {
			return err
		}
		if hash != d.Digest {
			return fmt.Errorf("blob digest mismatch for %s", d.Digest)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	if err := os.Link(src, dst); err != nil && !os.IsExist(err) {
		if err := writeAtomic(dst, func(w io.Writer) error {
			f, err := os.Open(src)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(w, f)
			return err
		}); err != nil {
			return err
		}
	}
	g.copied[d.Digest] = true
	return nil
}

func (g *archiveGraph) image(ctx context.Context, d v1.Descriptor) (*tarball.Descriptor, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if item, ok := g.images[d.Digest]; ok {
		return &item, nil
	}
	raw, err := os.ReadFile(filepath.Join(g.src, filepath.FromSlash(blobName(d.Digest))))
	if err != nil {
		return nil, err
	}
	// Check the manifest before following its descriptors. A corrupt archive
	// must not turn a content-addressed graph into a cycle.
	hash, size, err := v1.SHA256(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if hash != d.Digest || size != d.Size {
		return nil, fmt.Errorf("invalid manifest %s", d.Digest)
	}
	var item tarball.Descriptor
	switch {
	case d.MediaType.IsIndex():
		var index v1.IndexManifest
		if err := json.Unmarshal(raw, &index); err != nil {
			return nil, err
		}
		var preferred *tarball.Descriptor
		for _, child := range index.Manifests {
			// Only an entirely absent manifest is an unpulled variant. An
			// included manifest with a missing config or layer is corrupt.
			_, err := os.Stat(filepath.Join(g.src, filepath.FromSlash(blobName(child.Digest))))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			item, err := g.image(ctx, child)
			if err != nil {
				return nil, err
			}
			if preferred == nil || (child.Platform != nil && child.Platform.OS == "linux" && child.Platform.Architecture == "arm64") {
				preferred = item
			}
		}
		if preferred == nil {
			return nil, fmt.Errorf("no available images in index %s", d.Digest)
		}
		item = *preferred
	case d.MediaType.IsImage():
		var m v1.Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		if err := g.blob(m.Config); err != nil {
			return nil, err
		}
		item = tarball.Descriptor{Config: blobName(m.Config.Digest), Layers: []string{}}
		for _, layer := range m.Layers {
			if err := g.blob(layer); err != nil {
				return nil, err
			}
			item.Layers = append(item.Layers, blobName(layer.Digest))
		}
	default:
		return nil, fmt.Errorf("unsupported image media type %q", d.MediaType)
	}
	if err := g.blob(d); err != nil {
		return nil, err
	}
	if g.images == nil {
		g.images = map[v1.Hash]tarball.Descriptor{}
	}
	g.images[d.Digest] = item
	return &item, nil
}

func (cmd Command) saveImages(ctx context.Context, dir, file string, names []string) error {
	idx, err := openStore(dir)
	if err != nil {
		return err
	}
	m, err := idx.IndexManifest()
	if err != nil {
		return err
	}
	selected, err := selectImages(m.Manifests, names)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".save-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	graph := archiveGraph{src: dir, dst: stage, copied: map[v1.Hash]bool{}}
	var legacy tarball.Manifest
	for i, d := range selected {
		item, err := graph.image(ctx, d)
		if err != nil {
			return err
		}
		ref := d.Annotations[imageName]
		selected[i] = namedDescriptor(d, ref)
		if ref != "" && !strings.Contains(ref, "@") {
			n, err := reference.ParseNormalizedNamed(ref)
			if err != nil {
				return err
			}
			item.RepoTags = []string{reference.FamiliarString(n)}
		}
		legacy = append(legacy, *item)
	}
	m.Manifests = selected
	for name, value := range map[string]any{"index.json": m, "oci-layout": map[string]string{"imageLayoutVersion": "1.0.0"}, "manifest.json": legacy} {
		if err := writeAtomic(filepath.Join(stage, name), func(w io.Writer) error { return json.NewEncoder(w).Encode(value) }); err != nil {
			return err
		}
	}
	if file == "-" {
		return writeArchive(stage, cmd.Stdout)
	}
	return writeAtomic(file, func(w io.Writer) error { return writeArchive(stage, w) })
}

func (cmd Command) loadImages(ctx context.Context, dir, file string) error {
	input := cmd.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		input = f
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".load-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, "input.tar")
	if err := writeAtomic(archive, func(w io.Writer) error {
		return decompressArchive(w, input)
	}); err != nil {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	oci := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if path.Clean(h.Name) == "index.json" {
			oci = true
			break
		}
	}
	stage := filepath.Join(tmp, "publish")
	var entries []v1.Descriptor
	if oci {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		src := filepath.Join(tmp, "unpacked")
		if err := os.Mkdir(src, 0700); err != nil {
			return err
		}
		if err := extractResult(f, src); err != nil {
			return err
		}
		idx, err := layout.ImageIndexFromPath(src)
		if err != nil {
			return err
		}
		m, err := idx.IndexManifest()
		if err != nil {
			return err
		}
		if m.SchemaVersion != 2 {
			return fmt.Errorf("invalid OCI index version %d", m.SchemaVersion)
		}
		graph := archiveGraph{src: src, dst: stage, verify: true, copied: map[v1.Hash]bool{}}
		for _, d := range m.Manifests {
			if _, err := graph.image(ctx, d); err != nil {
				return err
			}
			raw := d.Annotations[imageName]
			if raw == "" {
				raw = d.Annotations[refName]
			}
			if raw != "" {
				n, err := reference.ParseDockerRef(raw)
				if err != nil {
					return err
				}
				if p, ok := n.(reference.Digested); ok && p.Digest().String() != d.Digest.String() {
					return fmt.Errorf("digest reference %s does not match %s", n, d.Digest)
				}
				raw = n.String()
			}
			entries = append(entries, namedDescriptor(d, raw))
		}
	} else {
		entries, err = loadDockerArchive(ctx, archive, stage)
		if err != nil {
			return err
		}
	}
	if len(entries) == 0 {
		return errors.New("archive contains no images")
	}
	if _, err := saveLayout(ctx, dir, stage, entries); err != nil {
		return err
	}
	for _, d := range entries {
		ref := d.Annotations[imageName]
		if ref == "" {
			ref = d.Digest.String()
		}
		fmt.Fprintln(cmd.Stdout, "Loaded image:", ref)
	}
	return nil
}

func decompressArchive(out io.Writer, src io.Reader) error {
	r := bufio.NewReader(src)
	header, _ := r.Peek(4)
	var decoded io.Reader = r
	switch {
	case len(header) >= 2 && header[0] == 0x1f && header[1] == 0x8b:
		g, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		defer g.Close()
		decoded = g
	case strings.HasPrefix(string(header), "BZh"):
		decoded = bzip2.NewReader(r)
	case string(header) == "\x28\xb5\x2f\xfd":
		z, err := zstd.NewReader(r)
		if err != nil {
			return err
		}
		defer z.Close()
		decoded = z
	}
	_, err := io.Copy(out, decoded)
	return err
}

func loadDockerArchive(ctx context.Context, archive, stage string) ([]v1.Descriptor, error) {
	manifest, err := tarball.LoadManifest(func() (io.ReadCloser, error) { return os.Open(archive) })
	if err != nil {
		return nil, fmt.Errorf("read Docker archive manifest: %w", err)
	}
	lp, err := layout.Write(stage, empty.Index)
	if err != nil {
		return nil, err
	}
	for _, entry := range manifest {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names := entry.RepoTags
		if len(names) == 0 {
			names = []string{""}
		}
		img, err := dockerArchiveImage(archive, entry)
		if err != nil {
			return nil, err
		}
		config, err := img.ConfigFile()
		if err != nil {
			return nil, err
		}
		if len(config.RootFS.DiffIDs) != len(entry.Layers) {
			return nil, fmt.Errorf("Docker archive config %s does not match its layers", entry.Config)
		}
		for _, raw := range names {
			if raw != "" {
				raw, err = imageTag(raw)
				if err != nil {
					return nil, err
				}
			}
			if err := lp.AppendImage(img, layout.WithAnnotations(map[string]string{imageName: raw})); err != nil {
				return nil, err
			}
		}
	}
	idx, err := lp.ImageIndex()
	if err != nil {
		return nil, err
	}
	m, err := idx.IndexManifest()
	if err != nil {
		return nil, err
	}
	return m.Manifests, nil
}

// The tarball reader selects an image by tag and accepts an untagged image
// only in a single-entry manifest. Present that entry first, then read the
// original archive for its config and layers without copying those blobs.
func dockerArchiveImage(archive string, entry tarball.Descriptor) (v1.Image, error) {
	data, err := json.Marshal(tarball.Manifest{entry})
	if err != nil {
		return nil, err
	}
	var prefix bytes.Buffer
	tw := tar.NewWriter(&prefix)
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0600, Size: int64(len(data))}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(data); err != nil {
		return nil, err
	}
	if err := tw.Flush(); err != nil {
		return nil, err
	}
	return tarball.Image(func() (io.ReadCloser, error) {
		f, err := os.Open(archive)
		if err != nil {
			return nil, err
		}
		return struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(prefix.Bytes()), f), f}, nil
	}, nil)
}
