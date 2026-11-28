package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/spf13/pflag"
)

func (cmd Command) imageCommand(ctx context.Context, command string, args []string) error {
	f := pflag.NewFlagSet(command, pflag.ContinueOnError)
	f.SetOutput(cmd.Stdout)
	var usage, platform, file string
	var quiet bool
	switch command {
	case "pull":
		usage = "[--platform PLATFORM] IMAGE"
		f.StringVar(&platform, "platform", "linux/arm64", "Image platform (linux/arm64 or linux/amd64)")
	case "images":
		usage = "[-q] [REPOSITORY[:TAG]]"
		f.BoolVarP(&quiet, "quiet", "q", false, "Only display image IDs")
	case "tag":
		usage = "SOURCE_IMAGE TARGET_IMAGE[:TAG]"
	case "save":
		usage = "[-o FILE] IMAGE [IMAGE...]"
		f.StringVarP(&file, "output", "o", "-", "Archive output file (default stdout)")
	case "load":
		usage = "[-i FILE]"
		f.StringVarP(&file, "input", "i", "-", "Archive input file (default stdin)")
	}
	f.Usage = func() {
		fmt.Fprintf(cmd.Stdout, "Usage: %s %s %s\n", cmd.Name, command, usage)
		f.PrintDefaults()
	}
	if err := f.Parse(args); errors.Is(err, pflag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	state, err := stateDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(state, "images")
	switch command {
	case "pull":
		if f.NArg() == 1 {
			p, err := imagePlatform(platform)
			if err != nil {
				return err
			}
			ref, err := reference.ParseDockerRef(f.Arg(0))
			if err != nil {
				return err
			}
			_, err = cmd.pullImage(ctx, state, ref.String(), p)
			return err
		}
	case "images":
		if f.NArg() <= 1 {
			return listImages(dir, f.Arg(0), quiet, cmd.Stdout)
		}
	case "tag":
		if f.NArg() == 2 {
			raw, err := localReference(f.Arg(0))
			if err != nil {
				return err
			}
			target, err := imageTag(f.Arg(1))
			if err != nil {
				return err
			}
			idx, err := openStore(dir)
			if err != nil {
				return err
			}
			m, err := idx.IndexManifest()
			if err != nil {
				return err
			}
			d, err := findImage(m.Manifests, raw)
			if err != nil {
				return err
			}
			_, err = saveLayout(ctx, dir, "", []v1.Descriptor{namedDescriptor(d, target)})
			return err
		}
	case "save":
		if f.NArg() > 0 {
			return cmd.saveImages(ctx, dir, file, f.Args())
		}
	case "load":
		if f.NArg() == 0 {
			return cmd.loadImages(ctx, dir, file)
		}
	}
	return fmt.Errorf("usage: %s %s %s", cmd.Name, command, usage)
}
