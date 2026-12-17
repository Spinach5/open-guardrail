package main

import (
	"os"

	"github.com/alibaba/open-guardrail/internal/buildinfo"
	"github.com/alibaba/open-guardrail/internal/ctlcmd"
)

func main() {
	if buildinfo.PrintClientVersion(os.Args[1:], os.Stdout) {
		return
	}
	os.Exit(ctlcmd.MCPPluginMain(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, resolveSpec))
}
