package hookcmd

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

// This is an issuance record, never a cached authorization or a credential.
type commandIssue struct {
	IssuedAt int64         `json:"issuedAt"`
	Action   commandAction `json:"action"`
	Server   string        `json:"server"`
	RunID    string        `json:"runId"`
}

func recordCommandIssue(issue commandIssue) error {
	home, err := localdaemon.Home()
	if err != nil {
		return err
	}
	var stale bool
	err = updateLedger(home, func(l *Ledger) {
		// A retried prepare may repair a missing issuance, never reorder it.
		for i := len(l.Commands) - 1; i >= 0; i-- {
			prior := l.Commands[i]
			if prior.Action != issue.Action {
				continue
			}
			if prior.RunID == issue.RunID && prior.Server == issue.Server {
				return
			}
			if prior.IssuedAt >= issue.IssuedAt {
				stale = true
				return
			}
			break
		}
		l.Commands = append(l.Commands, issue)
		if n := len(l.Commands); n > 2048 {
			l.Commands = l.Commands[n-2048:]
		}
	})
	if err != nil {
		return err
	}
	if stale {
		return errors.New("newer or concurrent issuance exists; check the command again")
	}
	return nil
}

var errServiceChanged = errors.New("service changed; previous evidence cannot authorize this retry")

func matchesCommandRun(run contract.PolicyRun, action commandAction) bool {
	var actual commandAction
	return run.SceneKey == action.Scene && run.PolicyRevisionId == action.Revision && run.SpecDigest == action.SpecDigest &&
		json.Unmarshal(run.ChangeSet, &actual) == nil && actual == action
}

func currentAllow(run contract.PolicyRun, now int64) bool {
	return run.Status == "FINISHED" && run.Result != nil && *run.Result == "PASS" &&
		run.Decision != nil && *run.Decision == "ALLOW" && run.DecisionExpiresAt != nil && *run.DecisionExpiresAt > now
}

func commandAllowed(ctx context.Context, o *options, a commandAction, rule commandRule) (bool, error) {
	home, err := localdaemon.Home()
	if err != nil {
		return false, err
	}
	ledger, err := readLedger(home)
	if err != nil {
		return false, err
	}
	// Only the newest issuance for this action can authorize a retry.
	for i := len(ledger.Commands) - 1; i >= 0; i-- {
		issue := ledger.Commands[i]
		if issue.Action != a {
			continue
		}
		client, err := connect(ctx, o, false)
		if err != nil {
			return false, err
		}
		if client.Server != issue.Server {
			return false, errServiceChanged
		}
		run, err := client.Run(ctx, issue.RunID)
		if err != nil {
			return false, err
		}
		if !matchesCommandRun(run, a) {
			return false, errors.New("issued Run does not match the registered command")
		}
		rev, err := client.CurrentRevision(ctx, a.Scene)
		if err != nil {
			return false, err
		}
		if rev.Id != a.Revision || *rev.Digest != a.SpecDigest {
			return false, rule.revisionError()
		}
		return currentAllow(run, time.Now().Unix()), nil
	}
	return false, nil
}
