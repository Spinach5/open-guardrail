package main

import (
	"os"

	"github.com/alibaba/open-guardrail/internal/buildinfo"
	"github.com/alibaba/open-guardrail/internal/packcmd"
)

func main() {
	if buildinfo.PrintClientVersion(os.Args[1:], os.Stdout) {
		return
	}
	os.Exit(packcmd.Main(os.Args[1:], os.Stdout, os.Stderr))
}
