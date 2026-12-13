package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func specObject(t *testing.T) map[string]any {
	t.Helper()
	canonical, _, err := Validate(validSpec)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(canonical), &object); err != nil {
		t.Fatal(err)
	}
	return object
}

func specField(object map[string]any, path string) (map[string]any, string) {
	parts := strings.Split(path, "/")
	var parent any = object
	for _, part := range parts[:len(parts)-1] {
		switch value := parent.(type) {
		case map[string]any:
			parent = value[part]
		case []any:
			// Each fixture starts with one Check and one evidence requirement.
			if part != "0" {
				panic("unexpected fixture index")
			}
			parent = value[0]
		}
	}
	return parent.(map[string]any), parts[len(parts)-1]
}

func encodeSpecObject(t *testing.T, object map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func requireSpecError(t *testing.T, raw, want string) {
	t.Helper()
	canonical, digest, err := Validate(raw)
	var validation *ValidationError
	if !errors.As(err, &validation) || err.Error() != want || canonical != "" || digest != "" {
		t.Fatalf("canonical=%q digest=%q err=%v; want %q without identity", canonical, digest, err, want)
	}
}

func TestSpecSchemaDefaultValidityMatchesGo(t *testing.T) {
	var schema map[string]any
	decoder := json.NewDecoder(strings.NewReader(documentSchemaJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&schema); err != nil {
		t.Fatal(err)
	}
	parent, field := specField(schema, "properties/spec/properties/validForSeconds/default")
	number, ok := parent[field].(json.Number)
	if !ok {
		t.Fatal("Schema default validity must be an integer")
	}
	seconds, err := number.Int64()
	if err != nil || seconds != DefaultValidForSeconds {
		t.Fatalf("Schema default validity %s differs from Go default %d: %v", number, DefaultValidForSeconds, err)
	}
}

func TestSpecSchemaClosedObjectsAndFieldTypes(t *testing.T) {
	const want = "Spec contains unknown fields or incorrect field types"
	for _, path := range []string{
		"extra", "metadata/extra", "spec/extra", "spec/checks/0/extra",
		"spec/checks/0/criteria/extra", "spec/checks/0/evidenceRequirements/0/extra",
	} {
		t.Run("unknown/"+path, func(t *testing.T) {
			object := specObject(t)
			parent, field := specField(object, path)
			parent[field] = "unexpected"
			requireSpecError(t, encodeSpecObject(t, object), want)
		})
	}
	for _, path := range []string{
		"apiVersion", "kind", "metadata", "metadata/name", "spec",
		"spec/description", "spec/instructions", "spec/checks",
		"spec/checks/0/id", "spec/checks/0/displayName", "spec/checks/0/description",
		"spec/checks/0/instructions", "spec/checks/0/criteria",
		"spec/checks/0/criteria/pass", "spec/checks/0/criteria/block", "spec/checks/0/criteria/unknown",
		"spec/checks/0/evidenceRequirements", "spec/checks/0/evidenceRequirements/0/id",
		"spec/checks/0/evidenceRequirements/0/description",
		"spec/checks/0/evidenceRequirements/0/appliesToVerdicts",
	} {
		t.Run("type/"+path, func(t *testing.T) {
			object := specObject(t)
			parent, field := specField(object, path)
			// Mapping values survive strict YAML scalar checks, reaching structure validation.
			parent[field] = map[string]any{"unexpected": "object"}
			requireSpecError(t, encodeSpecObject(t, object), want)
		})
	}
}

func TestSpecSchemaRequiredFieldsKeepErrors(t *testing.T) {
	const identity = "Expected apiVersion guardrail.open/v1alpha1, kind GuardrailSpec and a valid metadata.name"
	cases := map[string]string{
		"apiVersion":                              identity,
		"kind":                                    identity,
		"metadata":                                identity,
		"metadata/name":                           identity,
		"spec":                                    "spec.description must be non-blank and at most 1024 characters",
		"spec/description":                        "spec.description must be non-blank and at most 1024 characters",
		"spec/instructions":                       "spec.instructions must be non-blank and at most 8000 characters",
		"spec/checks":                             "spec.checks must contain 1–20 checks",
		"spec/checks/0/id":                        "Check 1 needs a unique valid id",
		"spec/checks/0/displayName":               "check.displayName must be non-blank and at most 128 characters",
		"spec/checks/0/description":               "check.description must be non-blank and at most 1024 characters",
		"spec/checks/0/instructions":              "check.instructions must be non-blank and at most 8000 characters",
		"spec/checks/0/criteria":                  "Check 1 needs criteria",
		"spec/checks/0/criteria/pass":             "check.criteria.pass must be non-blank and at most 2048 characters",
		"spec/checks/0/criteria/block":            "check.criteria.block must be non-blank and at most 2048 characters",
		"spec/checks/0/criteria/unknown":          "check.criteria.unknown must be non-blank and at most 2048 characters",
		"spec/checks/0/evidenceRequirements":      "Check 1 needs 1–20 evidence requirements",
		"spec/checks/0/evidenceRequirements/0/id": "Check 1 needs unique valid evidence ids",
		"spec/checks/0/evidenceRequirements/0/description":       "evidence.description must be non-blank and at most 1024 characters",
		"spec/checks/0/evidenceRequirements/0/appliesToVerdicts": "GuardrailSpec evidence requires appliesToVerdicts",
	}
	for path, want := range cases {
		t.Run(path, func(t *testing.T) {
			object := specObject(t)
			parent, field := specField(object, path)
			delete(parent, field)
			requireSpecError(t, encodeSpecObject(t, object), want)
		})
	}
}

func TestSpecSchemaTextLimitsAndUnicodeWhitespace(t *testing.T) {
	for _, field := range []struct {
		path, label string
		limit       int
	}{
		{"spec/description", "spec.description", 1024},
		{"spec/instructions", "spec.instructions", 8000},
		{"spec/checks/0/displayName", "check.displayName", 128},
		{"spec/checks/0/description", "check.description", 1024},
		{"spec/checks/0/instructions", "check.instructions", 8000},
		{"spec/checks/0/criteria/pass", "check.criteria.pass", 2048},
		{"spec/checks/0/criteria/block", "check.criteria.block", 2048},
		{"spec/checks/0/criteria/unknown", "check.criteria.unknown", 2048},
		{"spec/checks/0/evidenceRequirements/0/description", "evidence.description", 1024},
	} {
		t.Run(field.path, func(t *testing.T) {
			object := specObject(t)
			parent, key := specField(object, field.path)
			for _, unit := range []string{"界", "😀"} {
				text := strings.Repeat(unit, field.limit)
				parent[key] = text
				canonical, _, err := Validate(encodeSpecObject(t, object))
				if err != nil {
					t.Fatalf("rejected %d Unicode characters: %v", field.limit, err)
				}
				var decoded map[string]any
				if err := json.Unmarshal([]byte(canonical), &decoded); err != nil {
					t.Fatal(err)
				}
				got, key := specField(decoded, field.path)
				if got[key] != text {
					t.Fatal("canonicalization changed text")
				}
				parent[key] = text + unit
				requireSpecError(t, encodeSpecObject(t, object), fmt.Sprintf("%s must be non-blank and at most %d characters", field.label, field.limit))
			}
			for _, blank := range []string{"", " \t\r\n", "\u00a0\u1680\u2000\u2003\u202f\u3000"} {
				parent[key] = blank
				requireSpecError(t, encodeSpecObject(t, object), fmt.Sprintf("%s must be non-blank and at most %d characters", field.label, field.limit))
			}
		})
	}
}

func TestSpecSchemaIdentifiersMatchExistingNames(t *testing.T) {
	for _, path := range []string{"metadata/name", "spec/checks/0/id", "spec/checks/0/evidenceRequirements/0/id"} {
		t.Run(path, func(t *testing.T) {
			for _, id := range []string{
				"a", "a-b", "a0", "a" + strings.Repeat("b", 127),
				"", "A", "0a", "a-", "a_b", "a\n", "a" + strings.Repeat("b", 128),
			} {
				object := specObject(t)
				parent, key := specField(object, path)
				parent[key] = id
				_, _, err := Validate(encodeSpecObject(t, object))
				if (err == nil) != ValidName(id) {
					t.Fatalf("Spec identifier %q disagrees with the existing name rule: %v", id, err)
				}
			}
		})
	}
}

func TestSpecSchemaVerdictSets(t *testing.T) {
	const path = "spec/checks/0/evidenceRequirements/0/appliesToVerdicts"
	for _, verdicts := range [][]string{
		{"PASS"}, {"BLOCKED"}, {"UNKNOWN"}, {"UNKNOWN", "PASS"}, {"PASS", "BLOCKED", "UNKNOWN"},
	} {
		object := specObject(t)
		parent, key := specField(object, path)
		parent[key] = verdicts
		if _, _, err := Validate(encodeSpecObject(t, object)); err != nil {
			t.Fatalf("rejected valid verdicts %v: %v", verdicts, err)
		}
	}
	for _, verdicts := range [][]string{{}, {"ALLOW"}, {"pass"}, {"PASS", "PASS"}, {"PASS", "BLOCKED", "UNKNOWN", "PASS"}} {
		object := specObject(t)
		parent, key := specField(object, path)
		parent[key] = verdicts
		want := "Evidence appliesToVerdicts must contain unique PASS, BLOCKED or UNKNOWN values"
		if len(verdicts) == 0 {
			want = "GuardrailSpec evidence requires appliesToVerdicts"
		}
		requireSpecError(t, encodeSpecObject(t, object), want)
	}
}

func TestSpecSchemaArrayLimitsAndIDUniqueness(t *testing.T) {
	for _, field := range []struct {
		path, want string
	}{
		{"spec/checks", "spec.checks must contain 1–20 checks"},
		{"spec/checks/0/evidenceRequirements", "Check 1 needs 1–20 evidence requirements"},
	} {
		t.Run(field.path, func(t *testing.T) {
			object := specObject(t)
			parent, key := specField(object, field.path)
			first := parent[key].([]any)[0].(map[string]any)
			items := make([]any, 0, 21)
			for i := range 21 {
				item := map[string]any{}
				for key, value := range first {
					item[key] = value
				}
				item["id"] = fmt.Sprintf("item-%d", i)
				items = append(items, item)
			}
			for _, count := range []int{0, 1, 20, 21} {
				parent[key] = items[:count]
				if count == 0 || count == 21 {
					requireSpecError(t, encodeSpecObject(t, object), field.want)
				} else if _, _, err := Validate(encodeSpecObject(t, object)); err != nil {
					t.Fatalf("rejected %d items: %v", count, err)
				}
			}
			// Different objects with the same ID must still fail Go semantic validation.
			items[1].(map[string]any)["id"] = items[0].(map[string]any)["id"]
			items[1].(map[string]any)["description"] = "Different object, repeated ID"
			parent[key] = items[:2]
			want := "Check 2 needs a unique valid id"
			if field.path != "spec/checks" {
				want = "Check 1 needs unique valid evidence ids"
			}
			requireSpecError(t, encodeSpecObject(t, object), want)
		})
	}
}

func TestSpecSchemaAndSemanticErrorOrder(t *testing.T) {
	cases := []struct {
		name, raw, want string
	}{
		{
			"blank before later schema length failure",
			strings.Replace(strings.Replace(validSpec, "description: Check recovery readiness", `description: " "`, 1), "Inspect current state and provide evidence", strings.Repeat("x", 8001), 1),
			"spec.description must be non-blank and at most 1024 characters",
		},
		{
			"earlier schema length failure before blank",
			strings.Replace(strings.Replace(validSpec, "description: Check recovery readiness", "description: "+strings.Repeat("x", 1025), 1), "Inspect current state and provide evidence", `" "`, 1),
			"spec.description must be non-blank and at most 1024 characters",
		},
		{
			"unknown field before blank",
			strings.Replace(validSpec, "description: Check recovery readiness", `description: " "`, 1) + "extra: value\n",
			"Spec contains unknown fields or incorrect field types",
		},
		{
			"criteria blank before later schema length failure",
			strings.Replace(strings.Replace(validSpec, "Health is good", `" "`, 1), "Health is bad", strings.Repeat("x", 2049), 1),
			"check.criteria.pass must be non-blank and at most 2048 characters",
		},
	}
	for _, example := range cases {
		t.Run(example.name, func(t *testing.T) {
			for range 20 {
				requireSpecError(t, example.raw, example.want)
			}
		})
	}
}
