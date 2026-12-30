package main

import (
	"os"

	"github.com/mfenderov/scanbox/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
