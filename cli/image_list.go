package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/distribution/reference"
	"github.com/docker/go-units"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// imageInfo is one line of image list or compose images, and one element of
// their JSON output.
type imageInfo struct {
	Service   string     `json:"service,omitempty"` // Only in compose images.
	Name      string     `json:"name"`              // The repository as it is written, for example alpine.
	Tag       string     `json:"tag"`
	Reference string     `json:"reference"`           // The full name, or the digest of an image without one.
	Digest    string     `json:"digest,omitempty"`    // Empty for the image of a service that is not here yet.
	Platforms []string   `json:"platforms,omitempty"` // The variants that were pulled or built.
	Created   *time.Time `json:"created,omitempty"`
	Size      int64      `json:"size"` // What the image holds in the store.
}

// storedBlobs calls visit once for every blob that the entries need and the
// store can hold: each manifest that is present and, for an image, its config
// and layers. A platform of an index that was never pulled has no manifest.
func storedBlobs(dir string, entries []v1.Descriptor, visit func(v1.Descriptor)) error {
	seen := map[v1.Hash]bool{}
	var walk func(v1.Descriptor) error
	walk = func(d v1.Descriptor) error {
		if seen[d.Digest] {
			return nil
		}
		seen[d.Digest] = true
		if !d.MediaType.IsIndex() && !d.MediaType.IsImage() {
			visit(d)
			return nil
		}
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(blobName(d.Digest))))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		visit(d)
		var children []v1.Descriptor
		if d.MediaType.IsIndex() {
			var index v1.IndexManifest
			if err := json.Unmarshal(raw, &index); err != nil {
				return fmt.Errorf("read index %s: %w", d.Digest, err)
			}
			children = index.Manifests
		} else {
			var m v1.Manifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return fmt.Errorf("read manifest %s: %w", d.Digest, err)
			}
			children = append([]v1.Descriptor{m.Config}, m.Layers...)
		}
		for _, child := range children {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	for _, d := range entries {
		if err := walk(d); err != nil {
			return err
		}
	}
	return nil
}

// describeImage reads what the store holds of a catalog entry.
func describeImage(dir string, d v1.Descriptor) (imageInfo, error) {
	info := imageInfo{Name: "<none>", Tag: "<none>", Reference: d.Digest.String(), Digest: d.Digest.String()}
	if raw := d.Annotations[imageName]; raw != "" {
		ref, err := reference.ParseNormalizedNamed(raw)
		if err != nil {
			return info, err
		}
		info.Name, info.Reference = reference.FamiliarName(ref), raw
		if tagged, ok := ref.(reference.Tagged); ok {
			info.Tag = tagged.Tag()
		}
	}
	if len(d.Digest.Hex) < 12 {
		return info, errors.New("local image has no valid digest")
	}
	err := storedBlobs(dir, []v1.Descriptor{d}, func(blob v1.Descriptor) {
		info.Size += blob.Size
		if !blob.MediaType.IsConfig() {
			return
		}
		f, err := os.Open(filepath.Join(dir, filepath.FromSlash(blobName(blob.Digest))))
		if err != nil {
			return
		}
		defer f.Close()
		// The config of an attestation names no platform.
		config, err := v1.ParseConfigFile(f)
		if err != nil || config.OS == "" || config.OS == "unknown" {
			return
		}
		if platform := config.OS + "/" + config.Architecture; !slices.Contains(info.Platforms, platform) {
			info.Platforms = append(info.Platforms, platform)
		}
		if info.Created == nil && !config.Created.IsZero() {
			info.Created = &config.Created.Time
		}
	})
	return info, err
}

func listImages(dir string) ([]imageInfo, error) {
	idx, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	catalog, err := idx.IndexManifest()
	if err != nil {
		return nil, err
	}
	images := []imageInfo{}
	for _, d := range catalog.Manifests {
		info, err := describeImage(dir, d)
		if err != nil {
			return nil, err
		}
		images = append(images, info)
	}
	slices.SortStableFunc(images, func(a, b imageInfo) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Tag, b.Tag), cmp.Compare(a.Digest, b.Digest))
	})
	return images, nil
}

// writeImages prints images as a table, as JSON, or with quiet as the names
// that image delete and run take.
func writeImages(out io.Writer, images []imageInfo, format string, quiet, verbose bool) error {
	switch format {
	case "json":
		return json.NewEncoder(out).Encode(images)
	case "", "table":
	default:
		return fmt.Errorf("unsupported format %q, use table or json", format)
	}
	if quiet {
		for _, image := range images {
			if image.Digest != "" {
				fmt.Fprintln(out, familiarImage(image.Reference))
			}
		}
		return nil
	}
	services := slices.ContainsFunc(images, func(image imageInfo) bool { return image.Service != "" })
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	row := func(service, name, tag, digest, platform, created, size string) {
		columns := []string{name, tag, digest}
		if services {
			columns = append([]string{service}, columns...)
		}
		if verbose {
			columns = append(columns, platform, created, size)
		}
		fmt.Fprintln(w, strings.Join(columns, "\t"))
	}
	row("SERVICE", "NAME", "TAG", "DIGEST", "PLATFORM", "CREATED", "SIZE")
	for _, image := range images {
		digest, platform, created, size := "-", "-", "-", "-"
		if image.Digest != "" {
			_, hex, _ := strings.Cut(image.Digest, ":")
			digest = hex[:min(12, len(hex))]
			platform = strings.Join(image.Platforms, ",")
			size = units.HumanSizeWithPrecision(float64(image.Size), 3)
			if image.Created != nil {
				created = units.HumanDuration(time.Since(*image.Created)) + " ago"
			}
		}
		row(image.Service, image.Name, image.Tag, digest, platform, created, size)
	}
	return w.Flush()
}
