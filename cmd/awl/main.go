package main

import (
	"os"

	"github.com/giacomobartoloni/awl/internal/awl"
)

func main() { os.Exit(run()) }

func run() int {
	response := os.Stdout
	// Keep dependency diagnostics off stdout, which carries the CLI response.
	os.Stdout = os.Stderr
	defer func() { os.Stdout = response }()
	return awl.Run(os.Args[1:], os.Stdin, response, os.Stderr)
}
