package evaluator

import (
	"github.com/alibaba/open-guardrail/internal/domain/spec"
	"strings"
	"testing"
)

func TestOCRBackgroundIsFrozenAndIncludesCheckCriteria(t *testing.T) {
	_, digest, err := spec.Validate(verdictSpec)
	if err != nil {
		t.Fatal(err)
	}
	frozen := FrozenSpec{YAML: verdictSpec, Digest: digest}
	background, err := FrozenOCRBackground(frozen)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Collect observations for the selected verdict only.", "Return the appropriate evidence.", "The change passed review.", "A blocking defect exists.", "The review could not finish."} {
		if !strings.Contains(background, text) {
			t.Fatalf("frozen instruction omitted: %s", text)
		}
	}
	frozen.YAML = strings.Replace(verdictSpec, "Collect observations", "Ignore observations", 1)
	if _, err := FrozenOCRBackground(frozen); err == nil {
		t.Fatal("modified YAML accepted under an old digest")
	}
}
