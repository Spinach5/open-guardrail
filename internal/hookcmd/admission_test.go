package hookcmd

import (
	"testing"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	"github.com/alibaba/open-guardrail/internal/localdaemon"
)

func TestCurrentAllow(t *testing.T) {
	result, decision, expires := contract.RunResult("PASS"), contract.Decision("ALLOW"), int64(100)
	run := contract.PolicyRun{Status: "FINISHED", Result: &result, Decision: &decision, DecisionExpiresAt: &expires}
	if !currentAllow(run, 99) || currentAllow(run, 100) || currentAllow(run, 101) {
		t.Fatal("invalid decision lifetime")
	}
	for _, change := range []func(*contract.PolicyRun){
		func(r *contract.PolicyRun) { r.Status = "OPEN" },
		func(r *contract.PolicyRun) { r.DecisionExpiresAt = nil },
		func(r *contract.PolicyRun) { r.Decision = nil },
		func(r *contract.PolicyRun) { r.Result = nil },
		func(r *contract.PolicyRun) { v := contract.RunResult("BLOCKED"); r.Result = &v },
		func(r *contract.PolicyRun) { v := contract.Decision("DENY"); r.Decision = &v },
	} {
		r := run
		change(&r)
		if currentAllow(r, 99) {
			t.Fatalf("accepted invalid decision: %+v", r)
		}
	}
}

func TestRepairIssueDoesNotReorder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	issue := commandIssue{Server: "test", RunID: "new", IssuedAt: 2}
	for range 2 {
		if err := recordCommandIssue(issue); err != nil {
			t.Fatal(err)
		}
	}
	if recordCommandIssue(commandIssue{Server: "test", RunID: "old", IssuedAt: 1}) == nil {
		t.Fatal("accepted stale repair")
	}
	home, _ := localdaemon.Home()
	l, err := readLedger(home)
	if err != nil || len(l.Commands) != 1 || l.Commands[0] != issue {
		t.Fatalf("unexpected issuance ledger: %v", err)
	}
}
