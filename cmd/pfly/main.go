package main

import (
	"os"

	"github.com/reidransom/pfly-cli/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
