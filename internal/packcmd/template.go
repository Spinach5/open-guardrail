package packcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"github.com/spf13/cobra"
)

func bindOperation(ctx context.Context, s *pack.Store, client *localapi.Client, p *pack.Pack, entry *pack.Entry, agent string) error {
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	old := entries[entry.Name]
	op := p.Operation()
	if op.Agent == "all" {
		op.Agent = agent
	}
	op.Scene, op.SpecDigest = p.SceneKey(), p.SpecDigest
	previous := ""
	if old.Operation != nil && old.Operation.Scene == op.Scene {
		previous = old.Operation.Revision
	}
	rev, err := client.SyncCommandScene(ctx, localapi.SceneSpec{Key: op.Scene, Name: p.Manifest.Scene.Name, YAML: p.SpecYAML, Digest: p.SpecDigest}, previous)
	if err != nil {
		return err
	}
	op.Revision = rev.Id
	if old.Enabled && old.Operation != nil && old.Digest == entry.Digest && previous == rev.Id {
		op.Generation = old.Operation.Generation
	}
	if op.Generation == "" {
		op.Generation, err = localdaemon.ID()
		if err != nil {
			return err
		}
	}
	entry.Operation = &op
	return nil
}

// Use the same stdio proxy and ticket checks as --tool/--spec. Pin the
// installation at startup and check it again only on a matching call.
func serveMCP(cmd *cobra.Command, s *pack.Store, name string, downstream []string, connect func(context.Context, bool) (*localapi.Client, error), in io.Reader) error {
	entries, err := s.Entries()
	if err != nil {
		return err
	}
	entry := entries[name]
	if !entry.Enabled || entry.Operation == nil || entry.Operation.Tool == "" {
		return errors.New("expected an enabled project MCP template")
	}
	op := *entry.Operation
	resolve := func(ctx context.Context, _, _, _ string, retry bool) (ctlcmd.MCPSpec, error) {
		var result ctlcmd.MCPSpec
		project, err := s.VerifyOperation(name, op)
		if err != nil {
			return result, fmt.Errorf("%w; verify the template and restart the proxy", err)
		}
		client, err := connect(ctx, !retry)
		if err != nil {
			return result, err
		}
		rev, err := client.CurrentRevision(ctx, op.Scene)
		if err != nil {
			return result, err
		}
		if rev.Id != op.Revision || *rev.Digest != op.SpecDigest {
			return result, errors.New("active revision changed; inspect the installed template")
		}
		requirements, err := json.Marshal(project.Spec)
		if err != nil {
			return result, err
		}
		return ctlcmd.MCPSpec{Server: client.Server, Scene: op.Scene, Revision: rev.Id, Digest: op.SpecDigest, Requirements: string(requirements)}, nil
	}
	args := []string{"--tool", op.Tool, "--spec", filepath.Join(s.Repo, ".guardrail", "specs", name+".yaml"), "--"}
	if ctlcmd.MCPPluginMain(append(args, downstream...), in, cmd.OutOrStdout(), cmd.ErrOrStderr(), resolve) != 0 {
		return errors.New("pack MCP proxy stopped with an error")
	}
	return nil
}
