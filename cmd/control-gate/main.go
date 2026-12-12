package main

import (
	"fmt"
	"os"

	"github.com/orang-gaboets/octostate-control/internal/gate"
)

func main() {
	if err := gate.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "::error::The trusted gate status could not be verified.")
		os.Exit(1)
	}
}
