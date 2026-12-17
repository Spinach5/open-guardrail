package main

import (
	"os"

	"github.com/alibaba/open-guardrail/internal/buildinfo"
	"github.com/alibaba/open-guardrail/internal/hookcmd"
)

func main() {
	if buildinfo.PrintClientVersion(os.Args[1:], os.Stdout) {
		return
	}
	os.Exit(hookcmd.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
