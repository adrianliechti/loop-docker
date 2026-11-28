// Package cli provides the loop-docker commands for use in other Go CLIs.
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

// Command runs the Docker-style subcommands in the caller's process.
// Its zero value uses the name "loop-docker" and the process's standard streams.
type Command struct {
	Name   string   // Full invocation shown in help, for example "mytool docker".
	Stdin  *os.File // A terminal, file, or pipe. Interactive TTY mode requires a terminal.
	Stdout io.Writer
	Stderr io.Writer
}

// Run executes args starting with the subcommand name. It returns an ExitStatus
// when a container exits unsuccessfully. The caller owns signal and exit handling.
func (c Command) Run(ctx context.Context, args []string) error {
	if c.Name == "" {
		c.Name = "loop-docker"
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
	case "pull", "images", "tag", "save", "load":
		return c.imageCommand(ctx, args[0], args[1:])
	case "builder", "buildx", "container":
		group := args[0]
		command := "build"
		if group == "container" {
			command = "run"
		}
		c.Name += " " + group
		if len(args) < 2 || args[1] == "--help" || args[1] == "-h" {
			return c.Run(ctx, []string{command, "--help"})
		}
		if args[1] == command {
			return c.Run(ctx, args[1:])
		}
		if group == "buildx" && args[1] == "b" {
			return c.Run(ctx, append([]string{"build"}, args[2:]...))
		}
		return fmt.Errorf("unknown %s command %q", group, args[1])
	case "image":
		if len(args) < 2 || args[1] == "--help" || args[1] == "-h" {
			fmt.Fprintf(c.Stdout, "Usage: %s image {build|ls|pull|push|tag|save|load} [OPTIONS]\n", c.Name)
			return nil
		}
		switch args[1] {
		case "ls", "list":
			return c.imageCommand(ctx, "images", args[2:])
		case "pull", "tag", "save", "load":
			return c.imageCommand(ctx, args[1], args[2:])
		case "build", "push":
			c.Name += " image"
			return c.Run(ctx, args[1:])
		}
		return fmt.Errorf("unknown image command %q", args[1])
	case "login":
		return c.login(ctx, args[1:])
	case "build":
		b, err := parseBuild(args[1:], c.Stdin, c.Stdout, c.Name)
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		if err != nil {
			return err
		}
		return c.buildImage(ctx, b)
	case "run":
		o, err := parseRun(args[1:], c.Stdout, c.Name)
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		if err != nil {
			return err
		}
		return c.runContainer(ctx, o)
	case "push":
		usage := "Usage: " + c.Name + " push NAME[:TAG]"
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
			fmt.Fprintln(c.Stdout, usage)
			return nil
		}
		if len(args) != 2 {
			return errors.New(usage)
		}
		tag, err := imageTag(args[1])
		if err != nil {
			return err
		}
		return c.pushSaved(ctx, tag)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], c.usage())
	}
}

func (c Command) usage() string {
	return fmt.Sprintf(`Usage:
  %[1]s login [OPTIONS] [REGISTRY]
  %[1]s build [OPTIONS] CONTEXT
  %[1]s run [OPTIONS] IMAGE [COMMAND [ARG...]]
  %[1]s pull [--platform PLATFORM] IMAGE
  %[1]s images [-q] [REPOSITORY[:TAG]]
  %[1]s tag SOURCE_IMAGE TARGET_IMAGE[:TAG]
  %[1]s save [-o FILE] IMAGE [IMAGE...]
  %[1]s load [-i FILE]
  %[1]s push NAME[:TAG]

Build and run Linux AMD64 and ARM64 images.
Use '%[1]s COMMAND --help' for common options.`, c.Name)
}
