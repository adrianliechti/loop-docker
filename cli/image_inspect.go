package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// imageDetail is one element of what image inspect prints: what image list
// says of an image, and each of its platforms that the store holds.
type imageDetail struct {
	imageInfo
	MediaType types.MediaType `json:"mediaType"`
	Variants  []imageVariant  `json:"variants"`
}

type imageVariant struct {
	Platform v1.Platform    `json:"platform"`
	Digest   string         `json:"digest"` // Of its manifest.
	Size     int64          `json:"size"`   // Of its manifest, config and layers.
	Config   *v1.ConfigFile `json:"config"`
}

// inspectImages prints the images that the store has as a JSON array, and
// returns an error for the others.
func (cmd Command) inspectImages(dir string, refs []string) error {
	idx, err := openStore(dir)
	if err != nil {
		return err
	}
	catalog, err := idx.IndexManifest()
	if err != nil {
		return err
	}
	details := []imageDetail{}
	var failed []error
	for _, raw := range refs {
		ref, err := localReference(raw)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		d, err := findImage(catalog.Manifests, ref)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		info, err := describeImage(dir, d)
		if err != nil {
			failed = append(failed, fmt.Errorf("inspect %s: %w", raw, err))
			continue
		}
		detail := imageDetail{imageInfo: info, MediaType: d.MediaType, Variants: []imageVariant{}}
		if err := imageVariants(idx, d, &detail.Variants); err != nil {
			failed = append(failed, fmt.Errorf("inspect %s: %w", raw, err))
			continue
		}
		details = append(details, detail)
	}
	data, err := json.MarshalIndent(details, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.Stdout, string(data))
	return errors.Join(failed...)
}

// imageVariants adds the images below d that the store holds. A platform of
// an index that was never pulled has no manifest here, and an attestation
// names no platform.
func imageVariants(idx v1.ImageIndex, d v1.Descriptor, variants *[]imageVariant) error {
	if d.MediaType.IsIndex() {
		nested, err := idx.ImageIndex(d.Digest)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		m, err := nested.IndexManifest()
		if err != nil {
			return err
		}
		for _, child := range m.Manifests {
			if err := imageVariants(nested, child, variants); err != nil {
				return err
			}
		}
		return nil
	}
	if !d.MediaType.IsImage() {
		return nil
	}
	img, err := idx.Image(d.Digest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	m, err := img.Manifest()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	config, err := img.ConfigFile()
	if err != nil {
		return err
	}
	if config.OS == "" || config.OS == "unknown" {
		return nil
	}
	size := d.Size + m.Config.Size
	for _, layer := range m.Layers {
		size += layer.Size
	}
	*variants = append(*variants, imageVariant{
		Platform: v1.Platform{OS: config.OS, Architecture: config.Architecture, Variant: config.Variant},
		Digest:   d.Digest.String(), Size: size, Config: config,
	})
	return nil
}
