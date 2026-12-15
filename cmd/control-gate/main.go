package main

import (
	"fmt"
	"os"

	"github.com/orang-gaboets/octostate-control/internal/gate"
)

func main() {
	if err := gate.Run(os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "::error::Trusted gate operation failed.")
		os.Exit(1)
	}
}
