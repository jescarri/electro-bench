// Pack writes the bundle of a PlatformIO environment to standard output, for the tests on the Pi:
// pack <project> <env>
package main

import (
	"fmt"
	"os"

	"github.com/jescarri/electro-bench/internal/bundle"
)

func main() {
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(project, env string) error {
	b, err := bundle.FromProject(project, bundle.Choice{Env: env})
	if err != nil {
		return err
	}
	_, archive, err := bundle.Pack(b.Chip, b.Flash, b.Images)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(archive)
	return err
}
