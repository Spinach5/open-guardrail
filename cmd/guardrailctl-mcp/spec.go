package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

func selectedServer(server string) (string, bool) {
	if server == "" {
		server = os.Getenv("OPEN_GUARDRAIL_URL")
	}
	if server != "" {
		return server, true
	}
	if os.Getenv("GUARDRAIL_SERVER_EXPLICIT") == "true" {
		return os.Getenv("GUARDRAIL_SERVER_URL"), true
	}
	return "", false
}

// resolveSpec runs only for the exact tool. A retry never publishes a policy.
func resolveSpec(ctx context.Context, server, tool, file string, retry bool) (ctlcmd.MCPSpec, error) {
	var result ctlcmd.MCPSpec
	path, err := filepath.Abs(file)
	if err != nil {
		return result, err
	}
	raw, err := localdaemon.ReadRegular(path, spec.MaxYAMLBytes)
	if err != nil {
		return result, err
	}
	canonical, digest, err := spec.Validate(string(raw))
	if err != nil {
		return result, err
	}
	var doc spec.Document
	if err = json.Unmarshal([]byte(canonical), &doc); err != nil {
		return result, err
	}
	server, explicit := selectedServer(server)
	manager, err := localdaemon.New()
	if err != nil {
		return result, err
	}
	server, err = manager.Resolve(ctx, server, explicit, !retry)
	if err != nil {
		return result, err
	}
	client, err := localapi.New(ctx, server)
	if err != nil {
		return result, err
	}
	key := "mcp-" + localdaemon.Digest([]byte(path + "\x00" + tool + "\x00" + digest))[:32]
	source := localapi.SceneSpec{Key: key, Name: doc.Metadata.Name, YAML: string(raw), Digest: digest}
	var rev contract.PolicyRevision
	if retry {
		rev, err = client.CurrentRevision(ctx, key)
	} else {
		rev, err = client.SyncCommandScene(ctx, source, "")
	}
	if err != nil {
		return result, err
	}
	if rev.Digest == nil || *rev.Digest != digest || rev.Id == "" {
		return result, errors.New("active revision does not match the local MCP Spec")
	}
	return ctlcmd.MCPSpec{Server: server, Scene: key, Revision: rev.Id, Digest: digest, Requirements: canonical}, nil
}
