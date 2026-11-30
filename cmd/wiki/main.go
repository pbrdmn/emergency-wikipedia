package main

import (
	"fmt"
	"os"

	"github.com/pbrdmn/emergency-wikipedia/internal/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "wiki:", err)
		os.Exit(1)
	}
}
