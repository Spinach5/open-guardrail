package spec

import (
	"encoding/json"
	"os"
	"testing"
)

func TestK8sOpsGuardExample(t *testing.T) {
	raw, err := os.ReadFile("../../../integrations/k8s_ops/k8s-ops-guard.yaml")
	if err != nil {
		t.Fatal(err)
	}
	canonical, _, err := Validate(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	var document Document
	if err := json.Unmarshal([]byte(canonical), &document); err != nil {
		t.Fatal(err)
	}
	validFor, err := ResolveValidForSeconds(canonical)
	if err != nil || validFor != 60 || document.Metadata.Name != "k8s-ops-guard" {
		t.Fatalf("invalid example identity or validity: %q %d %v", document.Metadata.Name, validFor, err)
	}
	want := map[string]string{
		"replica-capacity":     "capacity-snapshot",
		"change-authorization": "change-record",
	}
	if len(document.Spec.Checks) != len(want) {
		t.Fatal("both capacity and authorization checks are required")
	}
	for _, check := range document.Spec.Checks {
		evidence := check.EvidenceRequirements
		if len(evidence) != 1 || evidence[0].ID != want[check.ID] {
			t.Fatalf("unexpected evidence requirement for %q: %+v", check.ID, evidence)
		}
		if len(evidence[0].AppliesToVerdicts) != 3 {
			t.Fatalf("%s must require evidence for PASS, BLOCKED and UNKNOWN", check.ID)
		}
	}
}
