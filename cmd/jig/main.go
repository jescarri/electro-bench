// Command jig uses the jig from the agent's machine.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/jescarri/electro-bench/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	c := &cli.CLI{Stdin: os.Stdin, Stdout: os.Stdout, Getenv: os.Getenv}
	exit := c.Run(ctx, os.Args[1:])
	stop()
	os.Exit(exit)
}
