package hookcmd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"github.com/alibaba/open-guardrail/internal/localapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
	"github.com/alibaba/open-guardrail/internal/pack"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

const overrideSpec = `apiVersion: guardrail.open/v1alpha1
kind: GuardrailSpec
metadata:
  name: local-manual-override-audit
spec:
  description: Record a bounded local manual exception without changing the denied review Run.
  instructions: This is an audit of a local confirmation, not a replacement semantic code review or human identity attestation.
  validForSeconds: 300
  checks:
    - id: manual-confirmation
      displayName: Local manual confirmation recorded
      description: Record the exact denied Run, pack, fingerprint, reason and expiry.
      instructions: PASS means the local confirmation was recorded with the stated bounds.
      criteria:
        pass: A local terminal confirmation supplied a reason for this exact short-lived exception.
        block: The requested exception identity or bounds do not match.
        unknown: The local confirmation could not be recorded.
      evidenceRequirements:
        - id: override
          description: Bounded exception record and its exact original denied Run.
          appliesToVerdicts: [PASS, BLOCKED, UNKNOWN]
`

func auditPack() *pack.Pack {
	_, digest, _ := spec.Validate(overrideSpec)
	p := &pack.Pack{SpecYAML: overrideSpec, SpecDigest: digest, Digest: localdaemon.Digest([]byte(overrideSpec))}
	p.Manifest.Scene.Key, p.Manifest.Scene.Name = "local-manual-override-audit", "Local manual override audit"
	return p
}

func validOverride(ctx context.Context, client *localapi.Client, ledger Ledger, issued Issued, denied contract.PolicyRun) bool {
	if denied.Status != "FINISHED" || denied.Decision == nil || *denied.Decision != "DENY" {
		return false
	}
	for i := len(ledger.Overrides) - 1; i >= 0; i-- {
		value := ledger.Overrides[i]
		if value.BlockedRunID != denied.Id || value.Server != client.Server || value.Repo != issued.Repo ||
			value.PackName != issued.PackName || value.Fingerprint != issued.Action.Fingerprint ||
			value.ExpiresAt <= time.Now().Unix() {
			continue
		}
		audit, err := client.Run(ctx, value.AuditRunID)
		if err != nil || audit.SceneKey != auditPack().SceneKey() || audit.SpecDigest != auditPack().SpecDigest ||
			audit.Status != "FINISHED" || audit.Result == nil || *audit.Result != "PASS" ||
			audit.Decision == nil || *audit.Decision != "ALLOW" || audit.DecisionExpiresAt == nil || *audit.DecisionExpiresAt <= time.Now().Unix() {
			return false
		}
		value.AuditRunID = ""
		var frozen Override
		return json.Unmarshal(audit.ChangeSet, &frozen) == nil && frozen == value
	}
	return false
}

func addOverride(root *cobra.Command, o *options, emit func(any) error) {
	var reason string
	command := &cobra.Command{Use: "override <blockedRunId>",
		Short: "Record a 5-minute local manual exception (PTY-capable agents are not strongly isolated)",
		Args:  cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			reason = strings.TrimSpace(reason)
			if utf8.RuneCountInString(reason) < 5 || utf8.RuneCountInString(reason) > 500 {
				return errors.New("--reason must contain 5-500 characters")
			}
			store, err := pack.NewStore(o.repo, o.scope)
			if err != nil {
				return err
			}
			ledger, err := readLedger(store.Home)
			if err != nil {
				return err
			}
			var issued *Issued
			for i := len(ledger.Runs) - 1; i >= 0; i-- {
				if ledger.Runs[i].RunID == args[0] && ledger.Runs[i].Repo == store.Repo {
					value := ledger.Runs[i]
					issued = &value
					break
				}
			}
			if issued == nil {
				return errors.New("Run was not issued by hook eval in this repository")
			}
			client, err := connect(cmd.Context(), o, false)
			if err != nil {
				return err
			}
			if client.Server != issued.Server {
				return errors.New("Run belongs to a different local service")
			}
			run, err := client.Run(cmd.Context(), issued.RunID)
			if err != nil {
				return err
			}
			if run.Status != "FINISHED" || run.Decision == nil || *run.Decision != "DENY" ||
				run.DecisionExpiresAt == nil || *run.DecisionExpiresAt <= time.Now().Unix() || !sameAction(run.ChangeSet, issued.Action) {
				return errors.New("override requires a current finished DENY for the exact issued action")
			}
			tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
			if err != nil {
				return errors.New("override requires a human-operated terminal")
			}
			defer tty.Close()
			if !isatty.IsTerminal(tty.Fd()) {
				return errors.New("override requires an interactive terminal")
			}
			number, err := rand.Int(rand.Reader, big.NewInt(10000))
			if err != nil {
				return err
			}
			code := fmt.Sprintf("%04d", number.Int64())
			fmt.Fprintf(tty, "Local exception: pack=%s Run=%s fingerprint=%s\nReason: %s\nThis is a local convenience confirmation, not strong agent isolation.\nType %s to confirm: ",
				issued.PackName, run.Id, issued.Action.Fingerprint, reason, code)
			answer, err := bufio.NewReader(tty).ReadString('\n')
			if err != nil || strings.TrimSpace(answer) != code {
				return errors.New("override confirmation did not match")
			}
			id, err := localdaemon.ID()
			if err != nil {
				return err
			}
			expiry := time.Now().Unix() + 300
			if *run.DecisionExpiresAt < expiry {
				expiry = *run.DecisionExpiresAt
			}
			value := Override{ID: id, BlockedRunID: run.Id, Server: client.Server, Repo: issued.Repo,
				PackName: issued.PackName, Fingerprint: issued.Action.Fingerprint, ExpiresAt: expiry, Reason: reason}
			p := auditPack()
			if _, err := client.EnsureScene(cmd.Context(), p); err != nil {
				return err
			}
			audit, credential, err := client.CreateRun(cmd.Context(), p.SceneKey(), value, nil)
			if err != nil {
				return err
			}
			encoded, _ := json.Marshal(value)
			snapshot := domainrun.SubmissionSnapshot{BaseSubmissionNo: audit.LatestSubmissionNo, FinishRun: true,
				Verdict: "PASS", Summary: "Bounded local manual exception recorded; original review remains DENY.",
				Checks: []domainrun.CheckSnapshot{{CheckID: "manual-confirmation", Verdict: "PASS", Summary: "Local terminal confirmation recorded.",
					Evidence: []domainrun.Observation{{RequirementID: "override", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano),
						QuerySummary: "Local terminal exception confirmation", ResultSummary: string(encoded)}}}}}
			if err := client.Submit(cmd.Context(), audit.Id, credential, snapshot); err != nil {
				return err
			}
			final, err := client.Run(cmd.Context(), audit.Id)
			if err != nil || final.Status != "FINISHED" || final.Decision == nil || *final.Decision != "ALLOW" {
				return errors.New("override audit Run did not finish successfully")
			}
			value.AuditRunID = audit.Id
			if err := updateLedger(store.Home, func(ledger *Ledger) { ledger.Overrides = append(ledger.Overrides, value) }); err != nil {
				return err
			}
			return emit(value)
		}}
	command.Flags().StringVar(&reason, "reason", "", "required reason for this exact local exception")
	root.AddCommand(command)
}
