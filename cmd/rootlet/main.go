package main

import (
	"fmt"
	"os"

	"github.com/tassis/rootlet/internal/cli"
)

const version = "0.1.0-dev"

func main() {
	if err := cli.NewRootCommand(version).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "rootlet:", err)
		os.Exit(1)
	}
}
