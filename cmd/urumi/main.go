package main

import (
	"fmt"
	"os"

	"github.com/Ranjandas/urumi/internal/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
