package ctlcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/alibaba/open-guardrail/internal/adapters/security"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/domain/resource"
	specdomain "github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/spf13/cobra"
)

// RootOptions supplies the environment-specific transport and rendering for
// the shared Scene, Policy, Binding and Run command tree.
type RootOptions struct {
	Name                    string
	Request                 func(context.Context, string, string, any, bool, string) (json.RawMessage, error)
	Emit                    func(json.RawMessage) error
	ReadFile                func(string, int64) ([]byte, error)
	Usage                   func(string) error
	Rejected                func(string) error
	InternalError           func(string) error
	Server                  func() string
	Stdout                  io.Writer
	SetOperationID          func(string)
	IncludeReportExport     bool
	IncludeCredentialRotate bool
	IsRetryable             func(error) bool
	WaitRetryAfter          func() time.Duration
}

type coreCLI struct {
	root *cobra.Command
	opts RootOptions
}

// NewRootCmd creates the shared core command tree for either CLI.
func NewRootCmd(opts RootOptions) *cobra.Command {
	root := &cobra.Command{Use: opts.Name, SilenceUsage: true, SilenceErrors: true}
	c := &coreCLI{root: root, opts: opts}
	c.addCoreCommands()
	return root
}

func segment(value string) string {
	// A literal dot segment is normalized away by URL parsers. These are valid
	// resource IDs, so retain their identity in the encoded request path.
	if value == "." || value == ".." {
		return strings.Repeat("%2E", len(value))
	}
	return url.PathEscape(value)
}

func (c *coreCLI) get(parent *cobra.Command, use, path string, args int) {
	parent.AddCommand(&cobra.Command{Use: use, Args: cobra.ExactArgs(args), RunE: func(cmd *cobra.Command, values []string) error {
		if (strings.HasPrefix(path, "/runtime/v1alpha1/runs/") || strings.HasPrefix(path, "/api/v1alpha1/runs/")) && !validRunResourceID.MatchString(values[0]) {
			return c.opts.Usage("invalid Run ID")
		}
		if path == "/api/v1alpha1/runs/{}/submissions/{}" && !validRunResourceID.MatchString(values[1]) {
			return c.opts.Usage("invalid Submission ID")
		}
		endpoint := path
		for _, value := range values {
			endpoint = strings.Replace(endpoint, "{}", segment(value), 1)
		}
		raw, err := c.opts.Request(cmd.Context(), "GET", endpoint, nil, true, "")
		if err != nil {
			return err
		}
		if err := validateCoreRead(path, values, raw); err != nil {
			return c.opts.InternalError(err.Error())
		}
		return c.opts.Emit(raw)
	}})
}

func validateCoreRead(path string, values []string, raw json.RawMessage) error {
	switch path {
	case "/runtime/v1alpha1/runs/{}":
		var value struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &value) != nil || value.ID != values[0] {
			return fmt.Errorf("invalid Run response")
		}
	case "/api/v1alpha1/runs/{}/submissions/{}":
		var value struct {
			ID    string `json:"id"`
			RunID string `json:"runId"`
		}
		if json.Unmarshal(raw, &value) != nil || value.ID != values[1] || value.RunID != values[0] {
			return fmt.Errorf("invalid stored Submission response")
		}
	case "/runtime/v1alpha1/runs/{}/policy-revision":
		var value struct {
			ID     string  `json:"id"`
			Digest *string `json:"digest"`
		}
		if json.Unmarshal(raw, &value) != nil || value.ID == "" || value.Digest == nil || *value.Digest == "" {
			return fmt.Errorf("invalid Run Revision response")
		}
	}
	return nil
}

func (c *coreCLI) addCoreCommands() {
	c.addSceneCommands()
	c.addPolicyCommands()
	c.addBindingCommands()
	c.addRunCommands()
}

func (c *coreCLI) addSceneCommands() {
	scene := &cobra.Command{Use: "scene", Short: "Inspect and initialize Scenes"}
	c.get(scene, "list", "/api/v1alpha1/scenes", 0)
	c.get(scene, "get <sceneKey>", "/api/v1alpha1/scenes/{}", 1)
	var key, name, spec, sceneOperation string
	create := &cobra.Command{Use: "create", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if key == "" || name == "" || spec == "" {
			return c.opts.Usage("--key, --name and --spec are required")
		}
		c.opts.SetOperationID(sceneOperation)
		data, err := c.opts.ReadFile(spec, specdomain.MaxYAMLBytes)
		if err != nil {
			return err
		}
		raw, err := c.opts.Request(cmd.Context(), "POST", "/api/v1alpha1/scenes/"+segment(key)+":initialize", map[string]any{"name": name, "defaultPolicyName": "default", "yaml": string(data)}, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	create.Flags().StringVar(&key, "key", "", "Scene key")
	create.Flags().StringVar(&name, "name", "", "display name")
	create.Flags().StringVar(&spec, "spec", "", "Spec YAML file")
	create.Flags().StringVar(&sceneOperation, "operation-id", "", "stable idempotency key for retries")
	scene.AddCommand(create)
	c.root.AddCommand(scene)
}

func (c *coreCLI) addPolicyCommands() {
	policy := &cobra.Command{Use: "policy", Short: "Manage Policy drafts and immutable Revisions"}
	var sceneKey string
	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if sceneKey == "" {
			return c.opts.Usage("--scene is required")
		}
		raw, err := c.opts.Request(cmd.Context(), "GET", "/api/v1alpha1/scenes/"+segment(sceneKey)+"/policies", nil, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	list.Flags().StringVar(&sceneKey, "scene", "", "Scene key")
	policy.AddCommand(list)
	c.get(policy, "get <policyId>", "/api/v1alpha1/policies/{}", 1)
	draft := &cobra.Command{Use: "draft", Short: "Read, save and publish a Policy draft"}
	c.get(draft, "get <policyId>", "/api/v1alpha1/policies/{}/draft", 1)
	var saveSpec, publishSpec, publishOperation string
	save := &cobra.Command{Use: "save <policyId>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if saveSpec == "" {
			return c.opts.Usage("--spec is required")
		}
		data, err := c.opts.ReadFile(saveSpec, specdomain.MaxYAMLBytes)
		if err != nil {
			return err
		}
		raw, err := c.opts.Request(cmd.Context(), "PUT", "/api/v1alpha1/policies/"+segment(args[0])+"/draft", map[string]string{"yaml": string(data)}, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	save.Flags().StringVar(&saveSpec, "spec", "", "Spec YAML file")
	publish := &cobra.Command{Use: "publish <policyId>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c.opts.SetOperationID(publishOperation)
		var data []byte
		if publishSpec != "" {
			var err error
			data, err = c.opts.ReadFile(publishSpec, specdomain.MaxYAMLBytes)
			if err != nil {
				return err
			}
		} else {
			raw, err := c.opts.Request(cmd.Context(), "GET", "/api/v1alpha1/policies/"+segment(args[0])+"/draft", nil, true, "")
			if err != nil {
				return err
			}
			var draft struct {
				Yaml string `json:"yaml"`
			}
			if json.Unmarshal(raw, &draft) != nil || draft.Yaml == "" {
				return c.opts.Usage("Policy draft has no YAML")
			}
			data = []byte(draft.Yaml)
		}
		raw, err := c.opts.Request(cmd.Context(), "POST", "/api/v1alpha1/policies/"+segment(args[0])+"/draft:publish", map[string]string{"yaml": string(data)}, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	publish.Flags().StringVar(&publishSpec, "spec", "", "reviewed Spec YAML file")
	publish.Flags().StringVar(&publishOperation, "operation-id", "", "stable idempotency key for retries")
	draft.AddCommand(save, publish)
	policy.AddCommand(draft)
	revision := &cobra.Command{Use: "revision", Short: "Inspect and activate immutable Revisions"}
	c.get(revision, "list <policyId>", "/api/v1alpha1/policies/{}/revisions", 1)
	c.get(revision, "get <revisionId>", "/api/v1alpha1/policy-revisions/{}", 1)
	var expected string
	activate := &cobra.Command{Use: "activate <policyId> <revisionId>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		body := map[string]any{"policyRevisionId": args[1]}
		if expected == "" {
			raw, err := c.opts.Request(cmd.Context(), "GET", "/api/v1alpha1/policies/"+segment(args[0]), nil, true, "")
			if err != nil {
				return err
			}
			var policy struct {
				ActiveRevisionID *string `json:"activeRevisionId"`
			}
			if json.Unmarshal(raw, &policy) != nil {
				return c.opts.Usage("invalid Policy response")
			}
			if policy.ActiveRevisionID != nil {
				body["expectedActiveRevisionId"] = *policy.ActiveRevisionID
			}
		} else {
			body["expectedActiveRevisionId"] = expected
		}
		raw, err := c.opts.Request(cmd.Context(), "PUT", "/api/v1alpha1/policies/"+segment(args[0])+"/active-revision", body, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	activate.Flags().StringVar(&expected, "expected-active", "", "optimistic lock Revision ID")
	revision.AddCommand(activate)
	policy.AddCommand(revision)
	c.root.AddCommand(policy)
}

func (c *coreCLI) addBindingCommands() {
	binding := &cobra.Command{Use: "binding", Short: "Manage exact Scene resource bindings"}
	var scene string
	var limit int
	var after string
	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if scene == "" || limit < 1 || limit > 100 {
			return c.opts.Usage("--scene and --limit 1-100 are required")
		}
		query := url.Values{"limit": {fmt.Sprint(limit)}}
		if after != "" {
			query.Set("after", after)
		}
		raw, err := c.opts.Request(cmd.Context(), "GET", "/api/v1alpha1/scenes/"+segment(scene)+"/bindings?"+query.Encode(), nil, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	list.Flags().StringVar(&scene, "scene", "", "Scene key")
	list.Flags().IntVar(&limit, "limit", 20, "page size (1-100)")
	list.Flags().StringVar(&after, "after", "", "cursor")
	binding.AddCommand(list)
	var setScene, kind, resourceID, policyID, revisionID string
	set := &cobra.Command{Use: "set", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if setScene == "" || kind == "" || resourceID == "" || policyID == "" {
			return c.opts.Usage("--scene, --kind, --resource-id and --policy-id are required")
		}
		body := map[string]any{"policyId": policyID}
		if revisionID != "" {
			body["policyRevisionId"] = revisionID
		}
		raw, err := c.opts.Request(cmd.Context(), "PUT", "/api/v1alpha1/scenes/"+segment(setScene)+"/bindings/"+segment(kind)+"/"+segment(resourceID), body, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	set.Flags().StringVar(&setScene, "scene", "", "Scene key")
	set.Flags().StringVar(&kind, "kind", "", "resource kind")
	set.Flags().StringVar(&resourceID, "resource-id", "", "exact resource ID")
	set.Flags().StringVar(&policyID, "policy-id", "", "Policy ID")
	set.Flags().StringVar(&revisionID, "revision-id", "", "optional Revision ID")
	binding.AddCommand(set)
	var deleteScene, deleteKind, deleteResource string
	deleteCmd := &cobra.Command{Use: "delete", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if deleteScene == "" || deleteKind == "" || deleteResource == "" {
			return c.opts.Usage("--scene, --kind and --resource-id are required")
		}
		raw, err := c.opts.Request(cmd.Context(), "DELETE", "/api/v1alpha1/scenes/"+segment(deleteScene)+"/bindings/"+segment(deleteKind)+"/"+segment(deleteResource), nil, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	deleteCmd.Flags().StringVar(&deleteScene, "scene", "", "Scene key")
	deleteCmd.Flags().StringVar(&deleteKind, "kind", "", "resource kind")
	deleteCmd.Flags().StringVar(&deleteResource, "resource-id", "", "exact resource ID")
	binding.AddCommand(deleteCmd)
	c.root.AddCommand(binding)
}

func (c *coreCLI) addRunCommands() {
	run := &cobra.Command{Use: "run", Short: "Create, inspect, wait and submit evaluation Runs"}
	c.get(run, "get <runId>", "/runtime/v1alpha1/runs/{}", 1)
	c.addRunList(run)
	c.addRunCreate(run)
	c.addRunWait(run)
	submission := &cobra.Command{Use: "submission", Short: "Inspect and submit persisted evidence"}
	c.get(submission, "list <runId>", "/api/v1alpha1/runs/{}/submissions", 1)
	c.get(submission, "get <runId> <submissionId>", "/api/v1alpha1/runs/{}/submissions/{}", 2)
	c.addSubmissionCreate(submission)
	run.AddCommand(submission)
	revision := &cobra.Command{Use: "revision"}
	c.get(revision, "get <runId>", "/runtime/v1alpha1/runs/{}/policy-revision", 1)
	run.AddCommand(revision)
	if c.opts.IncludeReportExport {
		report := &cobra.Command{Use: "report", Short: "Export the structured Run report"}
		var reportOutput string
		export := &cobra.Command{Use: "export <runId>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if !validRunResourceID.MatchString(args[0]) {
				return c.opts.Usage("invalid Run ID")
			}
			if cmd.Flags().Changed("output") && reportOutput == "" {
				return c.opts.Usage("--output cannot be empty")
			}
			raw, err := c.opts.Request(cmd.Context(), "GET", "/runtime/v1alpha1/runs/"+segment(args[0])+"/report", nil, true, "")
			if err != nil {
				return err
			}
			var report struct {
				Format string `json:"format"`
				Run    struct {
					ID string `json:"id"`
				} `json:"run"`
			}
			if json.Unmarshal(raw, &report) != nil || report.Format != "openguardrail.run-report.v1" || report.Run.ID != args[0] {
				return c.opts.InternalError("invalid Run report response")
			}
			if reportOutput == "" {
				return c.opts.Emit(raw)
			}
			file, err := os.OpenFile(reportOutput, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return c.opts.Usage("report output must be a new private file")
			}
			defer file.Close()
			complete := false
			defer func() {
				if !complete {
					os.Remove(reportOutput)
				}
			}()
			if _, err = file.Write(append(raw, '\n')); err != nil {
				return c.opts.InternalError("cannot write Run report")
			}
			if err := file.Sync(); err != nil {
				return c.opts.InternalError("cannot sync Run report")
			}
			complete = true
			return nil
		}}
		export.Flags().StringVar(&reportOutput, "output", "", "new private JSON report file (defaults to stdout)")
		report.AddCommand(export)
		run.AddCommand(report)
	}
	if c.opts.IncludeCredentialRotate {
		credential := &cobra.Command{Use: "credential", Short: "Rotate a Run Submission credential"}
		var credentialOutput, rotateOperation string
		rotate := &cobra.Command{Use: "rotate <runId>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if !validRunResourceID.MatchString(args[0]) {
				return c.opts.Usage("invalid Run ID")
			}
			if credentialOutput == "" {
				return c.opts.Usage("--output is required")
			}
			c.opts.SetOperationID(rotateOperation)
			file, err := os.OpenFile(credentialOutput, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return c.opts.Usage("credential output must be a new private file")
			}
			defer file.Close()
			complete := false
			defer func() {
				if !complete {
					os.Remove(credentialOutput)
				}
			}()
			raw, err := c.opts.Request(cmd.Context(), "POST", "/runtime/v1alpha1/runs/"+segment(args[0])+"/submission-credential:rotate", nil, true, "")
			if err != nil {
				return err
			}
			var token struct {
				RunID     string `json:"runId"`
				Token     string `json:"token"`
				ExpiresAt int64  `json:"expiresAt"`
			}
			if json.Unmarshal(raw, &token) != nil || token.RunID != args[0] || token.Token == "" {
				return c.opts.InternalError("invalid credential response; inspect Run state before retrying")
			}
			if err := json.NewEncoder(file).Encode(map[string]any{"server": c.opts.Server(), "runId": token.RunID, "token": token.Token, "expiresAt": token.ExpiresAt}); err != nil {
				return c.opts.InternalError("cannot save credential; inspect Run state before retrying")
			}
			if err := file.Sync(); err != nil {
				return c.opts.InternalError("cannot sync credential; inspect Run state before retrying")
			}
			complete = true
			_, err = fmt.Fprintln(c.opts.Stdout, "Run credential saved to the requested private file")
			return err
		}}
		rotate.Flags().StringVar(&credentialOutput, "output", "", "new private credential file")
		rotate.Flags().StringVar(&rotateOperation, "operation-id", "", "stable idempotency key for retries")
		credential.AddCommand(rotate)
		run.AddCommand(credential)
	}
	c.root.AddCommand(run)
}

func (c *coreCLI) addRunList(run *cobra.Command) {
	var scene, status, businessID, referenceKind, referenceID, cursor string
	var limit int
	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if limit < 1 || limit > 100 {
			return c.opts.Usage("--limit must be 1-100")
		}
		if (referenceKind == "") != (referenceID == "") {
			return c.opts.Usage("--reference-kind and --reference-id must be supplied together")
		}
		if referenceKind != "" && !(resource.Reference{Kind: referenceKind, ID: referenceID}).Valid() {
			return c.opts.Usage("invalid reference")
		}
		if cmd.Flags().Changed("business-id") && !runapp.ValidBusinessID(businessID) {
			return c.opts.Usage("invalid --business-id")
		}
		if status != "" && status != "OPEN" && status != "FINISHED" && status != "EXPIRED" {
			return c.opts.Usage("--status must be OPEN, FINISHED or EXPIRED")
		}
		query := url.Values{"limit": {fmt.Sprint(limit)}}
		for key, value := range map[string]string{"sceneKey": scene, "status": status, "businessId": businessID, "referenceKind": referenceKind, "referenceId": referenceID, "cursor": cursor} {
			if value != "" {
				query.Set(key, value)
			}
		}
		raw, err := c.opts.Request(cmd.Context(), "GET", "/runtime/v1alpha1/runs?"+query.Encode(), nil, true, "")
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	list.Flags().StringVar(&scene, "scene", "", "Scene key")
	list.Flags().StringVar(&status, "status", "", "OPEN, FINISHED, EXPIRED")
	list.Flags().StringVar(&businessID, "business-id", "", "business ID")
	list.Flags().StringVar(&referenceKind, "reference-kind", "", "reference kind")
	list.Flags().StringVar(&referenceID, "reference-id", "", "reference ID")
	list.Flags().StringVar(&cursor, "cursor", "", "page cursor")
	list.Flags().IntVar(&limit, "limit", 20, "page size")
	run.AddCommand(list)
}

func (c *coreCLI) addRunCreate(run *cobra.Command) {
	var scene, changeSet, credentialFile, businessID, resources, references, operation string
	create := &cobra.Command{Use: "create", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if scene == "" || changeSet == "" || credentialFile == "" {
			return c.opts.Usage("--scene, --change-set and --credential-file are required")
		}
		if cmd.Flags().Changed("business-id") && !runapp.ValidBusinessID(businessID) {
			return c.opts.Usage("invalid --business-id")
		}
		if cmd.Flags().Changed("resources") && resources == "" {
			return c.opts.Usage("--resources cannot be empty")
		}
		if cmd.Flags().Changed("references") && references == "" {
			return c.opts.Usage("--references cannot be empty")
		}
		c.opts.SetOperationID(operation)
		change, err := c.opts.ReadFile(changeSet, 256<<10)
		if err != nil || !json.Valid(change) {
			return c.opts.Usage("change-set must be a valid JSON file")
		}
		body := map[string]any{"sceneKey": scene, "changeSet": json.RawMessage(change)}
		if businessID != "" {
			body["businessId"] = businessID
		}
		if resources != "" {
			data, err := c.opts.ReadFile(resources, 256<<10)
			if err != nil || !json.Valid(data) {
				return c.opts.Usage("resources must be valid JSON")
			}
			var refs []resource.Reference
			if json.Unmarshal(data, &refs) != nil || !resource.ValidReferences(refs) {
				return c.opts.Usage("resources must contain 1-100 valid, distinct kind/id references")
			}
			body["policySelection"] = map[string]any{"resources": json.RawMessage(data)}
		}
		if references != "" {
			data, err := c.opts.ReadFile(references, 256<<10)
			if err != nil || !json.Valid(data) {
				return c.opts.Usage("references must be valid JSON")
			}
			var refs []resource.RunReference
			if json.Unmarshal(data, &refs) != nil || !resource.ValidRunReferences(refs) {
				return c.opts.Usage("invalid Run references")
			}
			body["references"] = json.RawMessage(data)
		}
		file, err := os.OpenFile(credentialFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return c.opts.Usage("credential output must be a new private file")
		}
		defer file.Close()
		complete := false
		defer func() {
			if !complete {
				os.Remove(credentialFile)
			}
		}()
		raw, err := c.opts.Request(cmd.Context(), "POST", "/runtime/v1alpha1/runs", body, true, "")
		if err != nil {
			return err
		}
		var response struct {
			Run                  json.RawMessage `json:"run"`
			SubmissionCredential struct {
				Token     string `json:"token"`
				RunID     string `json:"runId"`
				ExpiresAt int64  `json:"expiresAt"`
			} `json:"submissionCredential"`
		}
		if json.Unmarshal(raw, &response) != nil {
			return c.opts.InternalError("invalid Run creation response; inspect server state before retrying")
		}
		if response.SubmissionCredential.Token == "" && len(response.Run) == 0 {
			var replayed struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw, &replayed) == nil && replayed.ID != "" {
				return c.opts.Rejected("Run " + replayed.ID + " already exists; inspect the saved Submission Credential or rotate it for an OPEN Run")
			}
		}
		if response.SubmissionCredential.Token == "" || len(response.Run) == 0 {
			return c.opts.InternalError("invalid Run creation response; inspect server state before retrying")
		}
		var created struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(response.Run, &created) != nil || created.ID == "" || created.ID != response.SubmissionCredential.RunID {
			return c.opts.InternalError("Run and credential IDs do not match; inspect server state before retrying")
		}
		credential := map[string]any{"server": c.opts.Server(), "token": response.SubmissionCredential.Token, "runId": response.SubmissionCredential.RunID, "expiresAt": response.SubmissionCredential.ExpiresAt}
		if err = json.NewEncoder(file).Encode(credential); err != nil {
			return c.opts.InternalError("cannot save Run credential; inspect server state before retrying")
		}
		if err = file.Sync(); err != nil {
			return c.opts.InternalError("cannot sync Run credential; inspect server state before retrying")
		}
		complete = true
		return c.opts.Emit(response.Run)
	}}
	create.Flags().StringVar(&scene, "scene", "", "Scene key")
	create.Flags().StringVar(&changeSet, "change-set", "", "JSON change set")
	create.Flags().StringVar(&credentialFile, "credential-file", "", "new private credential file")
	create.Flags().StringVar(&businessID, "business-id", "", "business correlation ID")
	create.Flags().StringVar(&resources, "resources", "", "JSON resources file")
	create.Flags().StringVar(&references, "references", "", "JSON references file")
	create.Flags().StringVar(&operation, "operation-id", "", "stable idempotency key for retries")
	run.AddCommand(create)
}

func (c *coreCLI) addRunWait(run *cobra.Command) {
	var timeout, interval time.Duration
	wait := &cobra.Command{Use: "wait <runId>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if !validRunResourceID.MatchString(args[0]) {
			return c.opts.Usage("invalid Run ID")
		}
		if timeout < 0 || interval <= 0 {
			return c.opts.Usage("invalid wait duration")
		}
		started := time.Now()
		var deadline time.Time
		if timeout > 0 {
			deadline = started.Add(timeout)
		}
		var lastErr error
		var nextWait time.Duration
		for {
			ctx := cmd.Context()
			cancel := func() {}
			if !deadline.IsZero() {
				ctx, cancel = context.WithDeadline(ctx, deadline)
			} else {
				ctx, cancel = context.WithTimeout(ctx, waitContactTimeout)
			}
			raw, err := c.opts.Request(ctx, "GET", "/runtime/v1alpha1/runs/"+segment(args[0]), nil, true, "")
			cancel()
			if err != nil {
				if c.opts.IsRetryable == nil || !c.opts.IsRetryable(err) {
					return err
				}
				lastErr = err
				if c.opts.WaitRetryAfter != nil {
					nextWait = c.opts.WaitRetryAfter()
				}
			} else {
				var state struct {
					ID         string `json:"id"`
					Status     string `json:"status"`
					DeadlineAt int64  `json:"deadlineAt"`
				}
				if json.Unmarshal(raw, &state) != nil || state.ID != args[0] || state.DeadlineAt <= 0 {
					return c.opts.InternalError("invalid Run response")
				}
				runDeadline := time.Unix(state.DeadlineAt, 0).Add(waitDeadlineGrace)
				if deadline.IsZero() || runDeadline.Before(deadline) {
					deadline = runDeadline
				}
				switch state.Status {
				case "FINISHED":
					return c.opts.Emit(raw)
				case "EXPIRED":
					if err := c.opts.Emit(raw); err != nil {
						return err
					}
					return c.opts.InternalError("Run expired without a final Submission")
				}
				lastErr = nil
			}
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				if lastErr != nil && !errors.Is(lastErr, context.DeadlineExceeded) {
					return lastErr
				}
				return c.opts.InternalError("timed out waiting for Run to reach a terminal state")
			}
			if deadline.IsZero() && lastErr != nil && time.Since(started) >= waitContactTimeout {
				return lastErr
			}
			waitFor := interval
			if nextWait > waitFor {
				waitFor = nextWait
			}
			nextWait = 0
			if !deadline.IsZero() && time.Until(deadline) < waitFor {
				waitFor = time.Until(deadline)
			}
			if deadline.IsZero() && waitContactTimeout-time.Since(started) < waitFor {
				waitFor = waitContactTimeout - time.Since(started)
			}
			if waitFor < 0 {
				waitFor = 0
			}
			timer := time.NewTimer(waitFor)
			select {
			case <-cmd.Context().Done():
				timer.Stop()
				return cmd.Context().Err()
			case <-timer.C:
			}
		}
	}}
	wait.Flags().DurationVar(&timeout, "timeout", 0, "maximum wait (0 waits until Run deadline)")
	wait.Flags().DurationVar(&interval, "interval", time.Second, "poll interval")
	run.AddCommand(wait)
}

func (c *coreCLI) addSubmissionCreate(parent *cobra.Command) {
	var filePath, credentialFile, operation string
	create := &cobra.Command{Use: "create <runId>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if !validRunResourceID.MatchString(args[0]) {
			return c.opts.Usage("invalid Run ID")
		}
		if filePath == "" || credentialFile == "" {
			return c.opts.Usage("--file and --credential-file are required")
		}
		c.opts.SetOperationID(operation)
		data, err := c.opts.ReadFile(filePath, 1<<20)
		if err != nil || !json.Valid(data) {
			return c.opts.Usage("invalid Submission JSON file")
		}
		credentialData, err := security.ReadPrivateFile(credentialFile)
		if err != nil {
			return c.opts.Usage("credential file must be a private regular file")
		}
		var credential struct {
			Server string `json:"server"`
			RunID  string `json:"runId"`
			Token  string `json:"token"`
		}
		if json.Unmarshal(credentialData, &credential) != nil || credential.Server != c.opts.Server() || credential.RunID != args[0] || !strings.HasPrefix(credential.Token, "ogrt_") {
			return c.opts.Usage("credential file does not match this Run and server")
		}
		var body any
		if json.Unmarshal(data, &body) != nil {
			return c.opts.Usage("invalid Submission body")
		}
		raw, err := c.opts.Request(cmd.Context(), "POST", "/runtime/v1alpha1/runs/"+segment(args[0])+"/submissions", body, true, credential.Token)
		if err != nil {
			return err
		}
		return c.opts.Emit(raw)
	}}
	create.Flags().StringVar(&filePath, "file", "", "Submission JSON file")
	create.Flags().StringVar(&credentialFile, "credential-file", "", "Run credential file")
	create.Flags().StringVar(&operation, "operation-id", "", "stable idempotency key for retries")
	parent.AddCommand(create)
}
