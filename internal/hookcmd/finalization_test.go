package hookcmd

import (
	"context"
	"errors"
	"testing"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
	domainrun "github.com/alibaba/open-guardrail/internal/domain/run"
)

type finalizationClient struct {
	submit func(context.Context) error
	read   func(context.Context) (contract.PolicyRun, error)
}

func (c finalizationClient) Submit(ctx context.Context, _, _ string, _ domainrun.SubmissionSnapshot) error {
	return c.submit(ctx)
}

func (c finalizationClient) Run(ctx context.Context, _ string) (contract.PolicyRun, error) {
	return c.read(ctx)
}

func TestFinalizationSurvivesEvaluatorCancellationWithFreshReadBudget(t *testing.T) {
	type contextKey struct{}
	parent, cancel := context.WithCancel(context.WithValue(t.Context(), contextKey{}, "run-context"))
	cancel()
	var submitted context.Context
	client := finalizationClient{
		submit: func(ctx context.Context) error {
			submitted = ctx
			if ctx.Err() != nil || ctx.Value(contextKey{}) != "run-context" {
				t.Fatal("cancelled evaluator prevented bounded finalization or lost context values")
			}
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 12*time.Second {
				t.Fatal("submission is not time bounded")
			}
			return nil
		},
		read: func(ctx context.Context) (contract.PolicyRun, error) {
			if submitted == nil || submitted.Err() != context.Canceled || ctx.Err() != nil {
				t.Fatal("authoritative read reused the exhausted submission context")
			}
			before, _ := submitted.Deadline()
			after, ok := ctx.Deadline()
			if !ok || after.Before(before) || time.Until(after) > 12*time.Second {
				t.Fatal("authoritative read has no fresh bounded deadline")
			}
			return contract.PolicyRun{Id: "run-one"}, nil
		},
	}
	value, err := finishEvaluation(parent, client, "run-one", "credential", domainrun.SubmissionSnapshot{})
	if err != nil || value.Id != "run-one" {
		t.Fatalf("finalization failed: %v", err)
	}
}

func TestFinalizationDoesNotReadAfterUncertainSubmission(t *testing.T) {
	want := errors.New("submission outcome unknown")
	client := finalizationClient{
		submit: func(context.Context) error { return want },
		read: func(context.Context) (contract.PolicyRun, error) {
			t.Fatal("read after failed submission")
			return contract.PolicyRun{}, nil
		},
	}
	if _, err := finishEvaluation(t.Context(), client, "run", "credential", domainrun.SubmissionSnapshot{}); !errors.Is(err, want) {
		t.Fatalf("submission error was lost: %v", err)
	}
}
