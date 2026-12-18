// Package hookcmd supplies the separately distributed local Hook plugin.
package hookcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/ctlcmd"
	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/evaluator"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"github.com/spf13/cobra"
)

type options struct {
	repo, scope, agent, server, format, command, cwd, client, managedConfig, ocrBin, packName string

	selfTest   bool
	checkModel bool
}

type diagnosticKey struct{}

var errGateDenied = errors.New("action has no current authorization")

const hookBoundary = "Local convenience gate; untrusted hooks, manual terminal pushes, IDE pushes, script-file contents, helper executables and persistent shell functions are outside static inspection coverage."

func Main(args []string, in io.Reader, out, diagnostic io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	root := NewCommand(in, out, diagnostic)
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(diagnostic, err)
		// Every check failure, including usage/transport errors, is a blocking
		// exit code on the supported client Hook protocol.
		return 2
	}
	return 0
}

func NewCommand(in io.Reader, out, diagnostic io.Writer) *cobra.Command {
	o := &options{repo: ".", scope: "project", agent: "all", format: os.Getenv("GUARDRAIL_FORMAT")}
	if o.format == "" {
		o.format = "table"
	}
	root := &cobra.Command{Use: "guardrailctl-hook", Short: "Local command and ScenarioPack gates", Long: "Local command and ScenarioPack gates.\n\n" + hookBoundary, SilenceUsage: true, SilenceErrors: true}
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(diagnostic)
	root.PersistentFlags().StringVar(&o.repo, "repo", ".", "project directory")
	root.PersistentFlags().StringVar(&o.scope, "scope", "project", "project or user")
	root.PersistentFlags().StringVar(&o.agent, "agent", "all", "claude-code, codex, cline (opt-in), or all (Claude Code and Codex)")
	root.PersistentFlags().StringVar(&o.server, "server", "", "explicit loopback service origin")
	root.PersistentFlags().StringVar(&o.format, "format", o.format, "table, plain or json")
	root.PersistentFlags().StringVar(&o.command, "command", "", "exact proposed shell command; eval otherwise uses the last blocked action")
	root.PersistentFlags().StringVar(&o.cwd, "cwd", "", "working directory for --command")
	root.PersistentFlags().StringVar(&o.ocrBin, "ocr-bin", "", "trusted OCR executable")
	root.PersistentFlags().StringVar(&o.client, "client", "", "client identity supplied by the installed Hook")
	root.PersistentFlags().StringVar(&o.managedConfig, "managed-config", "", "installed client configuration path")
	_ = root.PersistentFlags().MarkHidden("client")
	_ = root.PersistentFlags().MarkHidden("managed-config")
	emit := func(value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return ctlcmd.RenderOutput(data, o.format, false, out)
	}
	check := &cobra.Command{Use: "check", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if o.client == "cline" && o.command == "" {
			commands, err := clineCommands(in)
			if err != nil {
				return err
			}
			for _, command := range commands {
				if err := checkEvent(cmd.Context(), o, command, o.repo, "Bash", true); err != nil {
					return err
				}
			}
			return nil
		}
		command, cwd, tool, event, err := readAction(o, in)
		if err != nil {
			return err
		}
		return checkEvent(cmd.Context(), o, command, cwd, tool, event)
	}}
	root.AddCommand(check)
	addCommandRules(root, o, emit)
	addPrepare(root, o, emit)
	eval := &cobra.Command{Use: "eval", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		result, err := evaluateAction(context.WithValue(cmd.Context(), diagnosticKey{}, diagnostic), o)
		if len(result) > 0 {
			if emitErr := emit(result); emitErr != nil {
				return emitErr
			}
		}
		return err
	}}
	eval.Flags().StringVar(&o.packName, "pack", "", "evaluate only this enabled pack")
	root.AddCommand(eval)
	var dryRun, skipService bool
	setup := &cobra.Command{Use: "setup", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		store, err := hookStore(o)
		if err != nil {
			return err
		}
		if !dryRun && !skipService {
			if _, err := connect(cmd.Context(), o, true); err != nil {
				return err
			}
		}
		records, err := Setup(store.Repo, o.scope, o.agent, dryRun)
		if err != nil {
			return err
		}
		if o.agent == "codex" || o.agent == "all" {
			fmt.Fprintln(diagnostic, "Codex: review and trust the current Hook in /hooks; configuration alone does not enable it.")
		}
		return emit(map[string]any{"configured": !dryRun, "dryRun": dryRun, "hooks": records, "hostState": "pending_host_verification"})
	}}
	setup.Flags().BoolVar(&dryRun, "dry-run", false, "show planned registration without changing state")
	setup.Flags().BoolVar(&skipService, "skip-service", false, "register without starting the local service")
	root.AddCommand(setup)
	var uninstallDry bool
	uninstall := &cobra.Command{Use: "uninstall", Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error {
		store, err := hookStore(o)
		if err != nil {
			return err
		}
		if err := Uninstall(store.Repo, o.scope, o.agent, uninstallDry); err != nil {
			return err
		}
		return emit(map[string]any{"removed": !uninstallDry, "dryRun": uninstallDry})
	}}
	uninstall.Flags().BoolVar(&uninstallDry, "dry-run", false, "inspect removal without changing state")
	root.AddCommand(uninstall)
	addDoctor(root, o, emit)
	addOverride(root, o, emit)
	daemon := &cobra.Command{Use: "daemon", Short: "Manage the private loopback SQLite service"}
	for _, verb := range []string{"status", "start", "stop"} {
		verb := verb
		var binary, dir string
		command := &cobra.Command{Use: verb, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := localdaemon.New()
			if err != nil {
				return err
			}
			switch verb {
			case "start":
				value, err := manager.Start(cmd.Context(), binary, dir)
				if err != nil {
					return err
				}
				return emit(value)
			case "stop":
				if err := manager.Stop(); err != nil {
					return err
				}
				return emit(map[string]any{"stopped": true})
			default:
				value, ready, err := manager.Status()
				if err != nil {
					return err
				}
				return emit(map[string]any{"ready": ready, "runtime": value})
			}
		}}
		if verb == "start" {
			command.Flags().StringVar(&binary, "server-bin", "", "trusted open-guardrail executable")
			command.Flags().StringVar(&dir, "data-dir", "", "managed SQLite data directory")
		}
		daemon.AddCommand(command)
	}
	root.AddCommand(daemon)
	return root
}

func connect(ctx context.Context, o *options, start bool) (*localapi.Client, error) {
	manager, err := localdaemon.New()
	if err != nil {
		return nil, err
	}
	server, explicit := o.server, o.server != ""
	if !explicit && os.Getenv("OPEN_GUARDRAIL_URL") != "" {
		server, explicit = os.Getenv("OPEN_GUARDRAIL_URL"), true
	}
	if !explicit && os.Getenv("GUARDRAIL_SERVER_EXPLICIT") == "true" {
		server, explicit = os.Getenv("GUARDRAIL_SERVER_URL"), true
	}
	server, err = manager.Resolve(ctx, server, explicit, start)
	if err != nil {
		return nil, err
	}
	return localapi.New(ctx, server)
}

func readAction(o *options, in io.Reader) (command, cwd, tool string, event bool, err error) {
	cwd, tool = o.cwd, "Bash"
	if cwd == "" {
		cwd = o.repo
	}
	if o.command != "" {
		return o.command, cwd, tool, false, nil
	}
	data, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return "", cwd, tool, false, errors.New("Hook input exceeds 1 MiB or cannot be read")
	}
	var value struct {
		Cwd   string                     `json:"cwd"`
		Tool  string                     `json:"tool_name"`
		Input map[string]json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(data, &value) != nil || value.Input == nil {
		return "", cwd, tool, false, errors.New("Hook requires a valid PreToolUse JSON event or --command")
	}
	if value.Cwd != "" {
		cwd = value.Cwd
	}
	if value.Tool != "" {
		tool = value.Tool
	}
	_ = json.Unmarshal(value.Input["command"], &command)
	if command == "" {
		_ = json.Unmarshal(value.Input["cmd"], &command)
	}
	if command == "" {
		var args []string
		if json.Unmarshal(value.Input["cmd"], &args) == nil && len(args) > 0 {
			quoted := make([]string, 0, len(args))
			for _, arg := range args {
				quoted = append(quoted, quote(arg))
			}
			command = strings.Join(quoted, " ")
		}
	}
	var workdir string
	_ = json.Unmarshal(value.Input["workdir"], &workdir)
	if workdir != "" {
		if filepath.IsAbs(workdir) {
			cwd = workdir
		} else {
			cwd = filepath.Join(cwd, workdir)
		}
	}
	if command == "" {
		return "", cwd, tool, true, errors.New("PreToolUse event has no shell command")
	}
	return command, cwd, tool, true, nil
}

func enabledHooks(store *pack.Store, client, tool string) ([]*pack.Pack, error) {
	entries, err := store.Effective()
	if err != nil {
		return nil, err
	}
	var values []*pack.Pack
	for _, entry := range entries {
		if entry.Operation != nil {
			continue
		}
		hook := false
		for _, channel := range entry.Channels {
			hook = hook || channel == "hook"
		}
		if !hook {
			continue
		}
		p, err := store.Cached(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name, err)
		}
		if p.Manifest.Trigger.Hook == nil {
			return nil, errors.New("enabled pack has no Hook trigger")
		}
		if tool != "" {
			match, err := regexp.MatchString(p.Manifest.Trigger.Hook.ToolMatcher, tool)
			if err != nil {
				return nil, fmt.Errorf("%s: invalid Hook toolMatcher: %w", entry.Name, err)
			}
			if !match {
				continue
			}
		}
		if client != "" {
			supported := false
			for _, value := range p.Manifest.Trigger.Hook.Clients {
				supported = supported || value == client
			}
			if !supported {
				continue
			}
		}
		values = append(values, p)
	}
	return values, nil
}

func checkEvent(ctx context.Context, o *options, command, cwd, tool string, event bool) error {
	if nonce := probeNonce(command); event && nonce != "" {
		if err := recordProbeBlock(o, nonce); err != nil {
			return err
		}
		return errors.New("OpenGuardrail host probe blocked before execution")
	}
	return checkAction(ctx, o, command, cwd, tool)
}

func checkAction(ctx context.Context, o *options, command, cwd, tool string) error {
	possiblePush, err := checkCommandRules(ctx, o, command, cwd)
	if err != nil {
		return err
	}
	if !possiblePush || !mayHavePushPack(cwd, command) {
		return nil
	}
	action, repo, matched, resolutionErr := resolveMatchedPush(command, cwd)
	if !matched {
		return nil
	}
	if repo == "" {
		var err error
		repo, err = pack.ProjectRoot(cwd)
		if err != nil {
			return resolutionErr
		}
	}
	store, err := pack.NewStore(repo, "project")
	if err != nil {
		return err
	}
	packs, err := enabledHooks(store, o.client, tool)
	if err != nil || len(packs) == 0 {
		return err
	}
	if resolutionErr != nil {
		return resolutionErr
	}
	if !o.selfTest {
		if err := rememberPending(store.Home, repo, command, cwd); err != nil {
			return err
		}
	}
	client, err := connect(ctx, o, false)
	if err != nil {
		return err
	}
	ledger, err := readLedger(store.Home)
	if err != nil {
		return err
	}
	var blocked []string
	policyOnly := true
	for _, p := range packs {
		project, err := store.ProjectPack(p)
		if err != nil {
			blocked = append(blocked, p.Manifest.Metadata.Name+": "+err.Error())
			policyOnly = false
			continue
		}
		p = project
		revision, err := client.CurrentRevision(ctx, p.SceneKey())
		if err != nil {
			blocked = append(blocked, p.Manifest.Metadata.Name+": "+err.Error())
			policyOnly = false
			continue
		}
		bound, err := bindAction(action, repo, p, *revision.Digest)
		if err == nil {
			err = authorize(ctx, client, ledger, repo, p, bound)
		}
		if err != nil {
			blocked = append(blocked, p.Manifest.Metadata.Name+": "+err.Error())
			policyOnly = policyOnly && errors.Is(err, errGateDenied)
		}
	}
	if len(blocked) > 0 {
		message := fmt.Sprintf("OpenGuardrail blocked this push:\n- %s\nEvaluate all matched packs: guardrailctl hook eval --repo %s",
			strings.Join(blocked, "\n- "), quote(repo))
		if policyOnly {
			return fmt.Errorf("%w: %s", errGateDenied, message)
		}
		return errors.New(message)
	}
	return nil
}

func sameAction(raw json.RawMessage, want Action) bool {
	var actual Action
	return json.Unmarshal(raw, &actual) == nil && actual == want
}

func authorize(ctx context.Context, client *localapi.Client, ledger Ledger, repo string, p *pack.Pack, action Action) error {
	for i := len(ledger.Runs) - 1; i >= 0; i-- {
		record := ledger.Runs[i]
		if record.Server != client.Server || record.Repo != repo || record.PackName != action.PackName || record.Action != action {
			continue
		}
		run, err := client.Run(ctx, record.RunID)
		if err != nil {
			return err
		}
		if run.SceneKey != p.SceneKey() || run.SpecDigest != action.SpecDigest || !sameAction(run.ChangeSet, action) {
			return errors.New("issued Run does not match the current pack and action")
		}
		if currentAllow(run, time.Now().Unix()) {
			return nil
		}
		if validOverride(ctx, client, ledger, record, run) {
			return nil
		}
		return fmt.Errorf("%w: Run %s has no current ALLOW or valid recorded override", errGateDenied, run.Id)
	}
	return fmt.Errorf("%w: no independently issued Run matches this action", errGateDenied)
}

type EvalResult struct {
	Pack     string   `json:"pack"`
	RunID    string   `json:"runId,omitempty"`
	Result   string   `json:"result"`
	Decision string   `json:"decision"`
	Report   string   `json:"report,omitempty"`
	Error    string   `json:"error,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

func evaluateAction(ctx context.Context, o *options) ([]EvalResult, error) {
	store, err := pack.NewStore(o.repo, o.scope)
	if err != nil {
		return nil, err
	}
	command, cwd := o.command, store.Repo
	if o.cwd != "" {
		cwd = o.cwd
	}
	if command == "" {
		var pending pendingAction
		if err := localdaemon.ReadJSON(pendingPath(store.Home, store.Repo), &pending); err != nil {
			return nil, errors.New("no blocked action is recorded; pass --command with the exact proposed Git push")
		}
		if time.Now().Unix()-pending.CreatedAt > 3600 {
			return nil, errors.New("blocked action context is stale; trigger the Hook again or pass --command")
		}
		command, cwd = pending.Command, pending.Cwd
	}
	action, repo, matched, err := ResolvePush(command, cwd)
	if err != nil {
		return nil, err
	}
	if !matched || repo != store.Repo {
		return nil, errors.New("eval requires a supported Git push in --repo")
	}
	packs, err := enabledHooks(store, "", "")
	if err != nil {
		return nil, err
	}
	client, err := connect(ctx, o, true)
	if err != nil {
		return nil, err
	}
	var results []EvalResult
	denied := false
	for _, p := range packs {
		if o.packName != "" && p.Manifest.Metadata.Name != o.packName {
			continue
		}
		result, err := evaluatePack(ctx, client, store, p, action, command, cwd, o.ocrBin)
		if err != nil {
			result.Error = err.Error()
			result.Result, result.Decision = "UNKNOWN", "DENY"
		}
		results = append(results, result)
		denied = denied || result.Decision != "ALLOW"
	}
	if len(results) == 0 {
		return results, errors.New("no matching enabled Hook pack")
	}
	if denied {
		return results, errors.New("one or more packs denied this push; inspect the Run and independent review report")
	}
	return results, nil
}

func evaluatePack(ctx context.Context, client *localapi.Client, store *pack.Store, p *pack.Pack, action Action, command, cwd, ocrBin string) (EvalResult, error) {
	result := EvalResult{Pack: p.Manifest.Metadata.Name, Result: "UNKNOWN", Decision: "DENY"}
	if err := store.PrepareProjectSpec(p); err != nil {
		return result, err
	}
	p, err := store.ProjectPack(p)
	if err != nil {
		return result, err
	}
	revision, err := client.SyncProjectScene(ctx, p)
	if err != nil {
		return result, err
	}
	canonical, digest, err := spec.Validate(revision.Yaml)
	if err != nil || revision.Digest == nil || digest != *revision.Digest {
		return result, errors.New("active Spec digest does not match its YAML")
	}
	var frozen spec.Document
	if json.Unmarshal([]byte(canonical), &frozen) != nil {
		return result, errors.New("cannot decode frozen Spec")
	}
	var selection pack.OCRSelection
	if p.Manifest.Evaluator.Type == "ocr" {
		selection, err = pack.ReadOCRSelection(store.Repo)
		if err != nil {
			return result, err
		}
	}
	action, err = bindActionSelection(action, store.Repo, p, digest, selection)
	if err != nil {
		return result, err
	}
	run, credential, err := client.CreateRun(ctx, p.SceneKey(), action,
		[]contract.RunReference{{Kind: "git-commit", Id: action.SrcCommitSHA}, {Kind: "git-branch", Id: action.DstRef}})
	if err != nil {
		return result, err
	}
	result.RunID = run.Id
	if run.SpecDigest != digest || !sameAction(run.ChangeSet, action) {
		return result, errors.New("Run was created with a different Spec or action; evaluate again against current state")
	}
	raw, _ := json.Marshal(action)
	input := evaluator.Input{SchemaVersion: evaluator.InputVersion, PackName: result.Pack, SceneKey: p.SceneKey(), RunID: run.Id,
		ActionContext: raw, FrozenSpec: evaluator.FrozenSpec{RevisionID: run.PolicyRevisionId, Digest: digest, YAML: revision.Yaml, Checks: evaluator.FreezeChecks(frozen.Spec.Checks)},
		Config:         p.Manifest.Evaluator.Config,
		TimeoutSeconds: p.Manifest.Evaluator.TimeoutSeconds}
	if p.Manifest.Evaluator.Type == "ocr" {
		input.OCRSelection = &selection
	}
	output, runErr := evaluator.Run(ctx, store.Repo, p, input, ocrBin)
	if writer, ok := ctx.Value(diagnosticKey{}).(io.Writer); ok && runErr != nil {
		if hint := evaluator.LocalDiagnostic(runErr); hint != "" {
			fmt.Fprintln(writer, hint)
		}
	}
	latest, _, _, resolutionErr := ResolvePush(command, cwd)
	if resolutionErr == nil {
		latest, resolutionErr = bindAction(latest, store.Repo, p, digest)
	}
	currentRevision, activeErr := client.CurrentRevision(ctx, p.SceneKey())
	if activeErr != nil || currentRevision.Digest == nil || *currentRevision.Digest != digest {
		resolutionErr = errors.New("active Spec changed during evaluation")
	}
	if resolutionErr != nil || latest != action {
		runErr = errors.New("Git action or review inputs changed during evaluation")
	}
	snapshot, err := evaluator.Snapshot(frozen, canonical, output, runErr, run.LatestSubmissionNo, time.Now())
	if err != nil {
		return result, err
	}
	final, err := finishEvaluation(ctx, client, run.Id, credential, snapshot)
	if err != nil {
		return result, err
	}
	if final.Status != "FINISHED" || final.Result == nil || final.Decision == nil || !sameAction(final.ChangeSet, action) {
		return result, errors.New("Run did not finish with the expected action identity")
	}
	result.Result, result.Decision = string(*final.Result), string(*final.Decision)
	record := Issued{RunID: run.Id, Server: client.Server, Repo: store.Repo, PackName: result.Pack, Action: action, CreatedAt: time.Now().Unix()}
	if err := updateLedger(store.Home, func(value *Ledger) { value.Runs = append(value.Runs, record) }); err != nil {
		return result, err
	}
	result.Report = filepath.Join(store.Home, "local", "reports", run.Id+".json")
	if err := localdaemon.WriteJSON(result.Report, output); err != nil {
		// The server decision and issuance ledger are already authoritative.
		// An optional local report must not turn a displayed ALLOW into DENY.
		result.Report = ""
		result.Warnings = append(result.Warnings, "Local review report could not be saved; the authoritative Run decision is unchanged.")
	}
	return result, nil
}

type evaluationRunClient interface {
	Submit(context.Context, string, string, domainrun.SubmissionSnapshot) error
	Run(context.Context, string) (contract.PolicyRun, error)
}

func finishEvaluation(ctx context.Context, client evaluationRunClient, runID, credential string, snapshot domainrun.SubmissionSnapshot) (contract.PolicyRun, error) {
	// Evaluation cancellation must still persist its terminal UNKNOWN/DENY
	// snapshot. Preserve context values, detach cancellation only for these
	// bounded finalization calls, and give the authoritative read its own budget.
	finalize := context.WithoutCancel(ctx)
	submitContext, cancelSubmit := context.WithTimeout(finalize, 12*time.Second)
	err := client.Submit(submitContext, runID, credential, snapshot)
	cancelSubmit()
	if err != nil {
		return contract.PolicyRun{}, err
	}
	readContext, cancelRead := context.WithTimeout(finalize, 12*time.Second)
	defer cancelRead()
	return client.Run(readContext, runID)
}
