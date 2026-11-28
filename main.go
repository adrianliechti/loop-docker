package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/adrianliechti/loop-docker/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	cli.QuietLogs()
	err := (cli.Command{}).Run(ctx, os.Args[1:])
	stop()
	if err != nil {
		var status cli.ExitStatus
		if errors.As(err, &status) {
			os.Exit(status.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "loop-docker:", err)
		os.Exit(1)
	}
}
