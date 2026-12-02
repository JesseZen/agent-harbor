package main

import (
	"os"

	"github.com/JesseZen/agent-harbor/bridge/ociplugin"
)

func main() {
	os.Exit(ociplugin.RunCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
