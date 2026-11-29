// Package cli provides the timmy commands for use in other Go CLIs.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
)

// QuietLogs discards output from the process-wide standard Logrus logger
// used by the virtual network. Embedding applications can opt in at startup.
func QuietLogs() {
	logrus.SetOutput(io.Discard)
}

// Command runs the subcommands in the caller's process.
// Its zero value uses the name "timmy" and the process's standard streams.
type Command struct {
	Name   string   // Full invocation shown in help, for example "mytool container".
	Stdin  *os.File // A terminal, file, or pipe. Interactive TTY mode requires a terminal.
	Stdout io.Writer
	Stderr io.Writer
}

// Run executes args starting with the subcommand name. It returns an ExitStatus
// when a container exits unsuccessfully. The caller owns signal and exit handling.
func (c Command) Run(ctx context.Context, args []string) error {
	if c.Name == "" {
		c.Name = "timmy"
	}
	if c.Stdin == nil {
		c.Stdin = os.Stdin
	}
	if c.Stdout == nil {
		c.Stdout = os.Stdout
	}
	if c.Stderr == nil {
		c.Stderr = os.Stderr
	}
	if len(args) == 0 {
		return errors.New(c.usage())
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprintln(c.Stdout, c.usage())
		return nil
	case "run":
		o, err := parseRun(args[1:], c.Stdout, c.Name)
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		if err != nil {
			return err
		}
		return c.runContainer(ctx, o)
	case "build":
		b, err := parseBuild(args[1:], c.Stdin, c.Stdout, c.Name)
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		if err != nil {
			return err
		}
		return c.buildImage(ctx, b)
	case "image", "i":
		return c.imageCommand(ctx, args[1:])
	case "registry", "r":
		c.Name += " registry"
		if len(args) > 1 && args[1] == "login" {
			return c.login(ctx, args[2:])
		}
		usage := fmt.Sprintf("Usage: %s login [OPTIONS] [SERVER]", c.Name)
		if len(args) > 1 && args[1] != "--help" && args[1] != "-h" && args[1] != "help" {
			return fmt.Errorf("unknown registry command %q\n%s", args[1], usage)
		}
		fmt.Fprintln(c.Stdout, usage)
		return nil
	case "compose":
		return c.compose(ctx, args[1:])
	}
	// The commands used to be spelled as Docker's are. Point to the new place.
	if moved, ok := map[string]string{
		"pull": "image pull", "push": "image push", "images": "image list", "tag": "image tag", "rmi": "image delete",
		"save": "image save", "load": "image load", "login": "registry login",
	}[args[0]]; ok {
		return fmt.Errorf("unknown command %q, use %s %s", args[0], c.Name, moved)
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], c.usage())
}

func (c Command) usage() string {
	return fmt.Sprintf(`Usage: %[1]s COMMAND

Containers:
  run           Run a container
  compose       Run the services of a Compose file

Images:
  build         Build an image from a Dockerfile
  image, i      Manage images: list, pull, push, tag, delete, save, load
  registry, r   Log in to a registry

Build and run Linux AMD64 and ARM64 images.
Use '%[1]s COMMAND --help' for options.`, c.Name)
}
