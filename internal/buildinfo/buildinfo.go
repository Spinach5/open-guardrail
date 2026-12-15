// Package buildinfo contains metadata injected at build time.
package buildinfo

import "io"

var Version = "dev"
var Commit = "unknown"

type Info struct {
	Version string `json:"version"`
	Commit  string `json:"-"`
}

func Current() Info { return Info{Version: Version, Commit: Commit} }

type PublicInfo struct {
	Version string `json:"version"`
}

func Public() PublicInfo { return PublicInfo{Version: Version} }

// PrintClientVersion handles the standalone local flag before CLI or plugin dispatch.
// Arguments forwarded to an MCP child must never trigger a version query.
func PrintClientVersion(args []string, out io.Writer) bool {
	if len(args) != 1 || args[0] != "--client-version" {
		return false
	}
	_, _ = io.WriteString(out, Version+"\n")
	return true
}
