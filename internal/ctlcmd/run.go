package ctlcmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/adapters/security"
	runapp "github.com/alibaba/open-guardrail/internal/application/run"
	"github.com/alibaba/open-guardrail/internal/domain/resource"
	rundomain "github.com/alibaba/open-guardrail/internal/domain/run"
)

const runResponseLimit = 2 << 20

var validRunResourceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)

type runOptions struct {
	server, tokenFile, scene, status, cursor, changeSetFile, submissionFile, operationID, runID, submissionID string
	limit                                                                                                     int
	resourcesFile, referencesFile, reportFile, businessID, referenceKind, referenceID                         string
	waitTimeout                                                                                               time.Duration
	waitInterval                                                                                              time.Duration
}

func runRun(args []string, out io.Writer) error {
	if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") {
		fmt.Fprintln(out, "Usage: guardrailctl run create|get|wait|report|revision|submission|list|submit|rotate-credential [flags]")
		fmt.Fprintln(out, "\nCommands:\n  create             Create an immutable Run and save its Submission Credential\n  get                Get one Run by ID\n  wait               Wait for one Run to reach FINISHED or EXPIRED\n  report             Export structured diagnostics and evidence fingerprints\n  revision           Read the immutable Revision selected by a Run\n  submission         Read a persisted Submission within a Run\n  list               List Runs in stable descending creation order\n  submit             Submit a complete Snapshot with a Run Submission Credential\n  rotate-credential  Replace and save the Submission Credential for an OPEN Run")
		return nil
	}
	if len(args) < 2 || (args[1] != "create" && args[1] != "get" && args[1] != "wait" && args[1] != "report" && args[1] != "revision" && args[1] != "submission" && args[1] != "list" && args[1] != "submit" && args[1] != "rotate-credential") {
		return usageError("usage: guardrailctl run create|get|wait|report|revision|submission|list|submit|rotate-credential [flags]")
	}
	command := args[1]
	opts, err := parseRunOptions(command, args[2:], out)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return usageError(err.Error())
	}
	var credential credentialFile
	if command == "submit" {
		credential, err = readSubmissionCredential(opts)
	}
	if err != nil {
		return err
	}
	limit := int64(runResponseLimit)
	if command == "revision" {
		limit = SpecResponseLimit
	}
	client, err := newCompatibleClient(opts.server, credential.Token, limit)
	if err != nil {
		return err
	}
	if command == "report" {
		result, err := client.generated.GetRunReportWithResponse(context.Background(), opts.runID)
		if err != nil {
			return transportError(err, false)
		}
		if err = validateResponse(result, runResponseLimit, "Run report", false); err != nil {
			return err
		}
		if result.StatusCode() != 200 || result.JSON200 == nil || result.JSON200.Run.Id != opts.runID || result.JSON200.Format != "openguardrail.run-report.v1" {
			return internalError("invalid Run report response")
		}
		return writeExport(opts.reportFile, result.Body, out)
	}
	if command == "revision" {
		result, err := client.generated.GetRunPolicyRevisionWithResponse(context.Background(), opts.runID)
		if err != nil {
			return transportError(err, false)
		}
		if err = validateResponse(result, limit, "Run content lookup", false); err != nil {
			return err
		}
		if result.JSON200 == nil || result.JSON200.Id == "" || (result.JSON200.Digest == nil || *result.JSON200.Digest == "") {
			return internalError("invalid Run Revision response")
		}
		_, err = out.Write(result.Body)
		return err
	}
	if command == "submission" {
		result, err := client.generated.GetRunSubmissionWithResponse(context.Background(), opts.runID, opts.submissionID)
		if err != nil {
			return transportError(err, false)
		}
		if err = validateResponse(result, runResponseLimit, "Run content lookup", false); err != nil {
			return err
		}
		if result.JSON200 == nil || result.JSON200.Id != opts.submissionID || result.JSON200.RunId != opts.runID {
			return internalError("invalid stored Submission response")
		}
		_, err = out.Write(result.Body)
		return err
	}
	if command == "get" {
		result, err := client.generated.GetPolicyRunWithResponse(context.Background(), opts.runID)
		if err != nil {
			return transportError(err, false)
		}
		if err = validateResponse(result, runResponseLimit, "Run lookup", false); err != nil {
			return err
		}
		if result.JSON200 == nil || result.JSON200.Id != opts.runID {
			return internalError("invalid Run response")
		}
		_, err = out.Write(result.Body)
		return err
	}
	if command == "wait" {
		return waitRun(opts, client, out)
	}
	if command == "list" {
		return listRuns(opts, client, out)
	}
	if command == "submit" {
		return submitRun(opts, client, out)
	}
	if command == "rotate-credential" {
		return rotateSubmissionCredential(opts, client, out)
	}
	return createRun(opts, client, out)
}

func parseRunOptions(command string, args []string, out io.Writer) (runOptions, error) {
	var opts runOptions
	flags := flag.NewFlagSet("run "+command, flag.ContinueOnError)
	flags.SetOutput(out)
	flags.StringVar(&opts.server, "server", defaultServerURL(), "service origin (HTTPS or literal loopback HTTP)")
	if command == "create" || command == "list" {
		flags.StringVar(&opts.businessID, "business-id", "", "optional business ID for grouping Runs")
	}
	if command == "create" {
		flags.StringVar(&opts.scene, "scene", "", "Scene key")
		flags.StringVar(&opts.resourcesFile, "resources", "", "optional JSON array file of trusted resource references (kind/id)")
		flags.StringVar(&opts.referencesFile, "references", "", "optional JSON array file of external Run references")
		flags.StringVar(&opts.changeSetFile, "change-set", "", "JSON object file")
		flags.StringVar(&opts.tokenFile, "submission-credential-file", "", "new private file for the Run Submission Credential")
		flags.StringVar(&opts.operationID, "operation-id", "", "stable retry identifier; generated when omitted")
	} else if command == "submit" {
		flags.StringVar(&opts.tokenFile, "submission-credential-file", "", "private Run Submission Credential file")
		flags.StringVar(&opts.submissionFile, "submission", "", "complete Submission Snapshot JSON file")
		flags.StringVar(&opts.operationID, "operation-id", "", "stable retry identifier; generated when omitted")
	} else if command == "rotate-credential" {
		flags.StringVar(&opts.tokenFile, "submission-credential-file", "", "new private file for the replacement Run Submission Credential")
	} else if command == "report" {
		flags.StringVar(&opts.reportFile, "output", "", "new private JSON file; defaults to stdout")
	} else if command == "wait" {
		flags.DurationVar(&opts.waitTimeout, "timeout", 0, "optional earlier limit; 0 waits until the Run deadline")
		flags.DurationVar(&opts.waitInterval, "interval", time.Second, "polling interval")
	} else if command == "list" {
		flags.StringVar(&opts.scene, "scene", "", "optional exact Scene key")
		flags.StringVar(&opts.status, "status", "", "optional Run status: OPEN, FINISHED or EXPIRED")
		flags.IntVar(&opts.limit, "limit", runapp.DefaultListLimit, "maximum Runs to return (1-100)")
		flags.StringVar(&opts.cursor, "cursor", "", "opaque cursor returned by the preceding page")
		flags.StringVar(&opts.referenceKind, "reference-kind", "", "external reference kind")
		flags.StringVar(&opts.referenceID, "reference-id", "", "external reference ID")
	}
	if command == "submission" {
		flags.StringVar(&opts.submissionID, "submission-id", "", "persisted Submission ID within the Run")
	}
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	if command == "get" || command == "wait" || command == "report" || command == "revision" || command == "submission" || command == "submit" || command == "rotate-credential" {
		if flags.NArg() != 1 {
			return opts, usageError("run " + command + " requires exactly one Run ID")
		}
		opts.runID = flags.Arg(0)
		if !validRunResourceID.MatchString(opts.runID) {
			return opts, usageError("invalid Run ID")
		}
	} else if flags.NArg() != 0 {
		return opts, usageError("unexpected positional arguments")
	}
	resourcesProvided, referencesProvided, businessProvided := false, false, false
	flags.Visit(func(current *flag.Flag) {
		if current.Name == "business-id" {
			businessProvided = true
		}
		if current.Name == "resources" {
			resourcesProvided = true
		}
		if current.Name == "references" {
			referencesProvided = true
		}
	})
	outputEmpty := false
	flags.Visit(func(current *flag.Flag) {
		if current.Name == "output" && opts.reportFile == "" {
			outputEmpty = true
		}
	})
	if outputEmpty {
		return opts, usageError("--output cannot be empty")
	}
	if businessProvided && !runapp.ValidBusinessID(opts.businessID) {
		return opts, usageError("--business-id must contain 1-128 UTF-8 bytes, without surrounding whitespace or control characters")
	}
	if resourcesProvided && opts.resourcesFile == "" {
		return opts, usageError("--resources cannot be empty")
	}
	if referencesProvided && opts.referencesFile == "" {
		return opts, usageError("--references cannot be empty")
	}
	if command == "list" && ((opts.referenceKind == "") != (opts.referenceID == "") || (opts.referenceKind != "" && !(resource.Reference{Kind: opts.referenceKind, ID: opts.referenceID}).Valid())) {
		return opts, usageError("--reference-kind and --reference-id must be valid and supplied together")
	}
	if command == "submission" && !validRunResourceID.MatchString(opts.submissionID) {
		return opts, usageError("--submission-id must be a valid Submission ID")
	}
	origin, err := parseServer(opts.server)
	if err != nil || origin.Path != "" {
		return opts, usageError("server must be an origin without credentials, path, query or fragment")
	}
	opts.server = origin.String()
	if command == "create" && (opts.scene == "" || opts.changeSetFile == "" || opts.tokenFile == "") {
		return opts, usageError("--scene, --change-set and --submission-credential-file are required")
	}
	if command == "submit" && (opts.submissionFile == "" || opts.tokenFile == "") {
		return opts, usageError("--submission and --submission-credential-file are required")
	}
	if command == "rotate-credential" && opts.tokenFile == "" {
		return opts, usageError("--submission-credential-file is required")
	}
	if command == "wait" {
		if opts.waitTimeout < 0 {
			return opts, usageError("--timeout must not be negative")
		}
		if opts.waitInterval <= 0 {
			return opts, usageError("--interval must be positive")
		}
	}
	if command == "list" {
		if opts.limit < 1 || opts.limit > runapp.MaxListLimit {
			return opts, usageError("--limit must be between 1 and 100")
		}
		if opts.status != "" && opts.status != "OPEN" && opts.status != "FINISHED" && opts.status != "EXPIRED" {
			return opts, usageError("--status must be OPEN, FINISHED or EXPIRED")
		}
	}
	return opts, nil
}

func listRuns(opts runOptions, client *apiClient, out io.Writer) error {
	limit := contract.RunLimit(opts.limit)
	params := &contract.ListPolicyRunsParams{Limit: &limit}
	if opts.status != "" {
		status := contract.RunStatusFilter(opts.status)
		params.Status = &status
	}
	if opts.scene != "" {
		scene := contract.RunSceneFilter(opts.scene)
		params.SceneKey = &scene
	}
	if opts.businessID != "" {
		businessID := contract.RunBusinessIDFilter(opts.businessID)
		params.BusinessId = &businessID
	}
	if opts.cursor != "" {
		cursor := contract.RunCursor(opts.cursor)
		params.Cursor = &cursor
	}
	if opts.referenceKind != "" {
		kind, id := contract.RunReferenceKindFilter(opts.referenceKind), contract.RunReferenceIDFilter(opts.referenceID)
		params.ReferenceKind, params.ReferenceId = &kind, &id
	}
	result, err := client.generated.ListPolicyRunsWithResponse(context.Background(), params)
	if err != nil {
		return transportError(err, false)
	}
	if err = validateResponse(result, runResponseLimit, "Run list", false); err != nil {
		return err
	}
	if result.JSON200 == nil || result.JSON200.Items == nil {
		return internalError("invalid Run list response")
	}
	_, err = out.Write(result.Body)
	return err
}

const (
	// waitDeadlineGrace lets a Run that expires exactly at its deadline be read once more.
	waitDeadlineGrace = 5 * time.Second
)

// waitContactTimeout bounds retries until the Run deadline is known.
var waitContactTimeout = 30 * time.Second

func waitRun(opts runOptions, client *apiClient, out io.Writer) error {
	var deadline time.Time
	if opts.waitTimeout > 0 {
		deadline = time.Now().Add(opts.waitTimeout)
	}
	started := time.Now()
	var lastErr error
	var nextWait time.Duration
	for {
		ctx, cancel := waitRequestContext(deadline, started)
		result, err := client.generated.GetPolicyRunWithResponse(ctx, opts.runID)
		cancel()
		contextExpired := err != nil && errors.Is(err, context.DeadlineExceeded)
		if err != nil {
			lastErr = transportError(err, false)
		} else if responseErr := validateResponse(result, runResponseLimit, "Run lookup", false); responseErr != nil {
			if result.StatusCode() == 0 || result.StatusCode() >= http.StatusInternalServerError ||
				result.StatusCode() == http.StatusTooManyRequests {
				lastErr = responseErr
				if result.StatusCode() == http.StatusTooManyRequests {
					nextWait = retryAfter(result.HTTPResponse)
				}
			} else {
				return responseErr
			}
		} else {
			if result.JSON200 == nil || result.JSON200.Id != opts.runID {
				return internalError("invalid Run response")
			}
			run := result.JSON200
			runDeadline := time.Unix(run.DeadlineAt, 0).Add(waitDeadlineGrace)
			if deadline.IsZero() || runDeadline.Before(deadline) {
				deadline = runDeadline
			}
			switch run.Status {
			case contract.PolicyRunStatusFINISHED:
				_, err = out.Write(result.Body)
				return err
			case contract.PolicyRunStatusEXPIRED:
				if _, err = out.Write(result.Body); err != nil {
					return err
				}
				return internalError("Run expired without a final Submission")
			}
			lastErr = nil
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			if lastErr != nil && !contextExpired {
				return lastErr
			}
			return internalError("timed out waiting for Run to reach a terminal state")
		}
		if deadline.IsZero() && lastErr != nil && time.Since(started) >= waitContactTimeout {
			return lastErr
		}
		wait := opts.waitInterval
		if nextWait > wait {
			wait = nextWait
		}
		nextWait = 0
		if !deadline.IsZero() {
			if remaining := time.Until(deadline); remaining < wait {
				wait = remaining
			}
		} else if remaining := waitContactTimeout - time.Since(started); remaining < wait {
			wait = remaining
		}
		if wait > 0 {
			time.Sleep(wait)
		}
	}
}

func waitRequestContext(deadline time.Time, started time.Time) (context.Context, context.CancelFunc) {
	if !deadline.IsZero() {
		return context.WithDeadline(context.Background(), deadline)
	}
	remaining := waitContactTimeout - time.Since(started)
	if remaining <= 0 {
		remaining = time.Millisecond
	}
	return context.WithTimeout(context.Background(), remaining)
}

func retryAfter(response *http.Response) time.Duration {
	if response == nil {
		return 0
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(response.Header.Get("Retry-After")))
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func submitRun(opts runOptions, client *apiClient, out io.Writer) error {
	payload, err := readInputFile(opts.submissionFile, rundomain.MaxSubmissionBytes)
	if err != nil {
		return usageError("submission must be a readable regular JSON file of at most 1 MiB")
	}
	if !json.Valid(payload) {
		return usageError("cannot read a valid Submission JSON file")
	}

	generatedOperationID := false
	if opts.operationID == "" {
		opts.operationID, err = newOperationID()
		if err != nil {
			return internalError("cannot generate operation ID")
		}
		generatedOperationID = true
	}
	result, err := client.generated.SubmitSnapshotWithBodyWithResponse(context.Background(), opts.runID,
		&contract.SubmitSnapshotParams{IdempotencyKey: opts.operationID}, "application/json", bytes.NewReader(payload))
	if err != nil {
		return preserveRunOperationID(transportError(err, true), generatedOperationID, opts.operationID)
	}
	if err = validateResponse(result, runResponseLimit, "Run submission", true); err != nil {
		if result.StatusCode() == 0 || result.StatusCode() >= http.StatusInternalServerError ||
			int64(len(result.GetBody())) > runResponseLimit {
			return preserveRunOperationID(err, generatedOperationID, opts.operationID)
		}
		return err
	}
	submission := result.JSON201
	if submission == nil {
		submission = result.JSON200
	}
	if submission == nil || submission.Id == "" || submission.RunId != opts.runID {
		return preserveRunOperationID(internalError("invalid Submission response"), generatedOperationID, opts.operationID)
	}
	_, err = out.Write(result.Body)
	return preserveRunOperationID(err, generatedOperationID, opts.operationID)
}

func readSubmissionCredential(opts runOptions) (credentialFile, error) {
	data, err := security.ReadPrivateFile(opts.tokenFile)
	if err != nil {
		return credentialFile{}, err
	}
	var saved credentialFile
	if json.Unmarshal(data, &saved) != nil || saved.Server != opts.server || saved.RunID != opts.runID ||
		!strings.HasPrefix(saved.Token, "ogrt_") {
		return credentialFile{}, errors.New("Run Submission Credential file does not match this server and Run")
	}
	return saved, nil
}

func createRun(opts runOptions, client *apiClient, out io.Writer) error {
	changeSet, err := readInputFile(opts.changeSetFile, rundomain.MaxChangeSetBytes)
	if err != nil {
		return usageError("changeSet must be a readable regular JSON file of at most 256 KiB")
	}

	if !json.Valid(changeSet) {
		return usageError("changeSet must contain valid JSON")
	}
	request := contract.CreatePolicyRunJSONRequestBody{SceneKey: opts.scene, ChangeSet: json.RawMessage(changeSet)}
	if opts.businessID != "" {
		request.BusinessId = &opts.businessID
	}
	if opts.resourcesFile != "" {
		refs, err := readRunResources(opts.resourcesFile)
		if err != nil {
			return err
		}
		request.PolicySelection = &contract.PolicySelection{Resources: &refs}
	}
	if opts.referencesFile != "" {
		data, err := readInputFile(opts.referencesFile, resource.MaxResources*8192)
		if err != nil {
			return usageError("references must be a readable JSON file")
		}
		var refs []resource.RunReference
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&refs) != nil || decoder.Decode(new(any)) != io.EOF || !resource.ValidRunReferences(refs) {
			return usageError("invalid Run references")
		}
		items := make([]contract.RunReference, len(refs))
		for i, ref := range refs {
			items[i] = contract.RunReference{Kind: ref.Kind, Id: ref.ID}
		}
		request.References = &items
	}
	generatedOperationID := false
	if opts.operationID == "" {
		opts.operationID, err = newOperationID()
		if err != nil {
			return internalError("cannot generate operation ID")
		}
		generatedOperationID = true
	}
	var created contract.PolicyRun
	err = saveNewCredential(opts.tokenFile, func() (credentialFile, error) {
		result, requestErr := client.generated.CreatePolicyRunWithResponse(context.Background(),
			&contract.CreatePolicyRunParams{IdempotencyKey: opts.operationID}, request)
		if requestErr != nil {
			return credentialFile{}, preserveRunOperationID(transportError(requestErr, true), generatedOperationID, opts.operationID)
		}
		if responseErr := validateResponse(result, runResponseLimit, "Run creation", true); responseErr != nil {
			if result.StatusCode() == 0 || result.StatusCode() >= http.StatusInternalServerError || int64(len(result.GetBody())) > runResponseLimit {
				responseErr = preserveRunOperationID(responseErr, generatedOperationID, opts.operationID)
			}
			return credentialFile{}, responseErr
		}
		if result.StatusCode() == http.StatusOK {
			if result.JSON200 == nil || !validRunResourceID.MatchString(result.JSON200.Id) {
				return credentialFile{}, internalError("invalid replayed Run response")
			}
			message := "Run " + result.JSON200.Id + " already exists; inspect the saved Submission Credential"
			if result.JSON200.Status == contract.PolicyRunStatusOPEN {
				message += " or use run rotate-credential for this OPEN Run"
			} else {
				message += "; use run get or run report to inspect its recorded result"
			}
			message += "; use a new --operation-id for a new attempt"
			return credentialFile{}, &commandError{kind: exitServerRejected, message: message}
		}
		if result.JSON201 == nil || result.JSON201.Run.Id == "" || result.JSON201.SubmissionCredential.Token == "" ||
			result.JSON201.SubmissionCredential.RunId != result.JSON201.Run.Id {
			return credentialFile{}, preserveRunOperationID(internalError("invalid Run creation response; do not automatically retry"), generatedOperationID, opts.operationID)
		}
		created = result.JSON201.Run
		return credentialFile{Server: opts.server, RunID: created.Id, Token: result.JSON201.SubmissionCredential.Token,
			ExpiresAt: result.JSON201.SubmissionCredential.ExpiresAt}, nil
	})
	if err != nil {
		if errors.Is(err, errCredentialOutputExists) {
			return usageError("Submission Credential file already exists; inspect it before retrying or use a new file for rotation")
		}
		return err
	}
	return json.NewEncoder(out).Encode(created)
}

func rotateSubmissionCredential(opts runOptions, client *apiClient, out io.Writer) error {
	err := saveNewCredential(opts.tokenFile, func() (credentialFile, error) {
		result, requestErr := client.generated.RotatePolicySubmissionCredentialWithResponse(context.Background(), opts.runID)
		if requestErr != nil {
			return credentialFile{}, transportError(requestErr, true)
		}
		if responseErr := validateResponse(result, runResponseLimit, "Run Submission Credential rotation", true); responseErr != nil {
			return credentialFile{}, responseErr
		}
		if result.JSON201 == nil || result.JSON201.Token == "" || result.JSON201.RunId != opts.runID {
			return credentialFile{}, internalError("invalid Submission Credential rotation response; do not automatically retry")
		}
		return credentialFile{Server: opts.server, RunID: opts.runID, Token: result.JSON201.Token,
			ExpiresAt: result.JSON201.ExpiresAt}, nil
	})
	if err != nil {
		if errors.Is(err, errCredentialOutputExists) {
			return usageError("replacement Run Submission Credential file already exists; use a new file path")
		}
		return err
	}
	_, err = fmt.Fprintln(out, "Run Submission Credential saved to the requested private file; no secret was printed.")
	return err
}

func preserveRunOperationID(err error, generated bool, operationID string) error {
	if err == nil || !generated {
		return err
	}
	message := err.Error()
	if !strings.Contains(message, "state may have changed") {
		message += "; state may have changed"
	}
	return &commandError{kind: commandExitCode(err), message: message + "; retry with --operation-id " + operationID}
}

func newOperationID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return "op_" + hex.EncodeToString(value[:]), nil
}

func newRunClient(server, token string) (*apiClient, error) {
	return newCompatibleClient(server, token, runResponseLimit)
}

// Resource identities come from the trusted caller, as in the HTTP API.
func readRunResources(path string) ([]contract.ResourceReference, error) {
	data, err := readInputFile(path, 64<<10)
	if err != nil {
		return nil, usageError("--resources must be a readable regular JSON file of at most 64 KiB")
	}
	var refs []resource.Reference
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&refs); err != nil {
		return nil, usageError("--resources must contain a JSON array of kind/id references")
	}
	if decoder.Decode(new(any)) != io.EOF || len(refs) == 0 || !resource.ValidReferences(refs) {
		return nil, usageError("--resources must contain 1-100 valid, distinct kind/id references")
	}
	result := make([]contract.ResourceReference, len(refs))
	for i, ref := range refs {
		result[i] = contract.ResourceReference{Kind: ref.Kind, Id: ref.ID}
	}
	return result, nil
}
