// Package spec owns policy document validation, canonicalization and content identity.
package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	MaxYAMLBytes           = 1 << 20
	DefaultValidForSeconds = int64(3600)
	// MaxValidForSeconds keeps the schema's only numeric field within the
	// IEEE 754 safe-integer range used by RFC 8785 / ECMAScript consumers.
	MaxValidForSeconds = int64(1<<53 - 1)
)

var (
	keyPattern      = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,126}[a-z0-9])?$`)
	durationPattern = regexp.MustCompile(`^[1-9][0-9]*$`)
)

type Document struct {
	APIVersion string `yaml:"apiVersion" json:"apiVersion"`
	Kind       string `yaml:"kind" json:"kind"`
	Metadata   struct {
		Name string `yaml:"name" json:"name"`
	} `yaml:"metadata" json:"metadata"`
	Spec struct {
		Description     string  `yaml:"description" json:"description"`
		Instructions    string  `yaml:"instructions" json:"instructions"`
		ValidForSeconds *int64  `yaml:"validForSeconds,omitempty" json:"validForSeconds,omitempty"`
		Checks          []Check `yaml:"checks" json:"checks"`
	} `yaml:"spec" json:"spec"`
}
type Check struct {
	ID                   string                `yaml:"id" json:"id"`
	DisplayName          string                `yaml:"displayName" json:"displayName"`
	Description          string                `yaml:"description" json:"description"`
	Instructions         string                `yaml:"instructions" json:"instructions"`
	Criteria             *Criteria             `yaml:"criteria" json:"criteria"`
	EvidenceRequirements []EvidenceRequirement `yaml:"evidenceRequirements" json:"evidenceRequirements"`
}
type Criteria struct {
	Pass    string `yaml:"pass" json:"pass"`
	Block   string `yaml:"block" json:"block"`
	Unknown string `yaml:"unknown" json:"unknown"`
}
type EvidenceRequirement struct {
	ID                string   `yaml:"id" json:"id"`
	Description       string   `yaml:"description" json:"description"`
	AppliesToVerdicts []string `yaml:"appliesToVerdicts" json:"appliesToVerdicts"`
}
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }
func invalid(message string) error       { return &ValidationError{message} }

// ValidName is shared by resource creation and YAML metadata validation.
func ValidName(name string) bool { return keyPattern.MatchString(name) }

// Name reads identity from a possibly incomplete Draft without validating its checks.
// Malformed documents remain editable but cannot establish or change identity.
func Name(raw string) (string, error) {
	root, err := decodeYAML(raw)
	if err != nil {
		return "", err
	}
	var doc struct {
		Metadata struct {
			Name string `yaml:"name"`
		} `yaml:"metadata"`
	}
	if root.Decode(&doc) != nil || !ValidName(doc.Metadata.Name) {
		return "", invalid("Spec needs a valid metadata.name")
	}
	return doc.Metadata.Name, nil
}

func decodeYAML(raw string) (*yaml.Node, error) {
	if len(raw) > MaxYAMLBytes || !utf8.ValidString(raw) {
		return nil, invalid("Spec must be UTF-8 and at most 1 MiB (1,048,576 bytes)")
	}
	var root yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(raw))
	if decoder.Decode(&root) != nil {
		return nil, invalid("Spec must contain one valid YAML document")
	}
	if decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, invalid("Only one YAML document is allowed")
	}
	count := 0
	if err := validateNode(&root, 0, &count, nil); err != nil {
		return nil, err
	}
	return &root, nil
}

// Validate accepts the v1alpha1 schema. Validity durations are positive safe
// integers; all other scalar values are strings. No aliases, custom tags,
// unknown fields, implicit scalar coercions or extra YAML documents are accepted.
func Validate(raw string) (string, string, error) {
	root, err := decodeYAML(raw)
	if err != nil {
		return "", "", err
	}
	var value any
	if root.Decode(&value) != nil {
		return "", "", invalid("Spec contains unknown fields or incorrect field types")
	}
	structure, err := validateStructure(value)
	if err != nil {
		return "", "", err
	}
	var doc Document
	if root.Decode(&doc) != nil {
		return "", "", invalid("Spec contains unknown fields or incorrect field types")
	}
	if structure.has("apiVersion") || structure.has("kind") || structure.has("metadata/name") {
		return "", "", invalid("Expected apiVersion guardrail.open/v1alpha1, kind GuardrailSpec and a valid metadata.name")
	}
	if err := structure.validateText(doc.Spec.Description, "spec.description", "spec/description", 1024); err != nil {
		return "", "", err
	}
	if err := structure.validateText(doc.Spec.Instructions, "spec.instructions", "spec/instructions", 8000); err != nil {
		return "", "", err
	}
	if doc.Spec.ValidForSeconds == nil {
		defaultValidity := DefaultValidForSeconds
		doc.Spec.ValidForSeconds = &defaultValidity
	}
	if err := validateValidity(*doc.Spec.ValidForSeconds); err != nil {
		return "", "", err
	}
	if structure.has("spec/checks") {
		return "", "", invalid("spec.checks must contain 1–20 checks")
	}
	ids := map[string]bool{}
	for i, check := range doc.Spec.Checks {
		checkPath := fmt.Sprintf("spec/checks/%d", i)
		if structure.has(checkPath+"/id") || ids[check.ID] {
			return "", "", invalid(fmt.Sprintf("Check %d needs a unique valid id", i+1))
		}
		ids[check.ID] = true
		if err := structure.validateText(check.DisplayName, "check.displayName", checkPath+"/displayName", 128); err != nil {
			return "", "", err
		}
		if err := structure.validateText(check.Description, "check.description", checkPath+"/description", 1024); err != nil {
			return "", "", err
		}
		if err := structure.validateText(check.Instructions, "check.instructions", checkPath+"/instructions", 8000); err != nil {
			return "", "", err
		}
		if structure.has(checkPath + "/criteria") {
			return "", "", invalid(fmt.Sprintf("Check %d needs criteria", i+1))
		}
		for _, criterion := range []struct{ field, value string }{
			{"pass", check.Criteria.Pass},
			{"block", check.Criteria.Block},
			{"unknown", check.Criteria.Unknown},
		} {
			if err := structure.validateText(criterion.value, "check.criteria."+criterion.field, checkPath+"/criteria/"+criterion.field, 2048); err != nil {
				return "", "", err
			}
		}
		if structure.has(checkPath + "/evidenceRequirements") {
			return "", "", invalid(fmt.Sprintf("Check %d needs 1–20 evidence requirements", i+1))
		}
		evidenceIDs := map[string]bool{}
		for j, req := range check.EvidenceRequirements {
			requirementPath := fmt.Sprintf("%s/evidenceRequirements/%d", checkPath, j)
			if structure.has(requirementPath+"/id") || evidenceIDs[req.ID] {
				return "", "", invalid(fmt.Sprintf("Check %d needs unique valid evidence ids", i+1))
			}
			evidenceIDs[req.ID] = true
			if err := structure.validateText(req.Description, "evidence.description", requirementPath+"/description", 1024); err != nil {
				return "", "", err
			}
			if structure.has(requirementPath+"/appliesToVerdicts") && len(req.AppliesToVerdicts) == 0 {
				return "", "", invalid("GuardrailSpec evidence requires appliesToVerdicts")
			}
			if structure.below(requirementPath + "/appliesToVerdicts") {
				return "", "", invalid("Evidence appliesToVerdicts must contain unique PASS, BLOCKED or UNKNOWN values")
			}
		}
	}
	// Every structural violation must be accounted for above before producing
	// an identity, including any constraints added to the schema in the future.
	if len(structure) != 0 {
		return "", "", invalid("Spec contains unknown fields or incorrect field types")
	}
	data, _ := json.Marshal(doc)
	var tree any
	jsonDecoder := json.NewDecoder(bytes.NewReader(data))
	jsonDecoder.UseNumber()
	_ = jsonDecoder.Decode(&tree)
	var out strings.Builder
	canonicalValue(&out, tree)
	canonical := out.String()
	sum := sha256.Sum256([]byte(canonical))
	return canonical, hex.EncodeToString(sum[:]), nil
}
func validityIntegerPath(path []string) bool {
	return len(path) == 2 && path[0] == "spec" && path[1] == "validForSeconds"
}

func validateValidity(seconds int64) error {
	if seconds < 1 || seconds > MaxValidForSeconds {
		return invalid(fmt.Sprintf("spec.validForSeconds must be an integer from 1 to %d", MaxValidForSeconds))
	}
	return nil
}

func validateNode(n *yaml.Node, depth int, count *int, path []string) error {
	*count += 1
	if depth > 16 || *count > 4096 {
		return invalid("Spec nesting or node limit exceeded")
	}
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return invalid("YAML anchors and aliases are not supported")
	}
	switch n.Kind {
	case yaml.DocumentNode:
	case yaml.MappingNode:
		if n.Tag != "!!map" {
			return invalid("Custom YAML tags are not supported")
		}
		keys := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			if key.Tag != "!!str" || key.Kind != yaml.ScalarNode || keys[key.Value] {
				return invalid("YAML mapping keys must be unique strings")
			}
			keys[key.Value] = true
			if err := validateNode(key, depth+1, count, path); err != nil {
				return err
			}
			if err := validateNode(n.Content[i+1], depth+1, count, append(path, key.Value)); err != nil {
				return err
			}
		}
		return nil
	case yaml.SequenceNode:
		if n.Tag != "!!seq" {
			return invalid("Custom YAML tags are not supported")
		}
		for _, child := range n.Content {
			if err := validateNode(child, depth+1, count, path); err != nil {
				return err
			}
		}
		return nil
	case yaml.ScalarNode:
		if validityIntegerPath(path) {
			if n.Tag != "!!int" || !durationPattern.MatchString(n.Value) {
				return invalid("Spec validForSeconds must be a positive base-10 integer without leading zeros")
			}
			seconds, err := strconv.ParseInt(n.Value, 10, 64)
			if err != nil {
				return invalid(fmt.Sprintf("spec.validForSeconds must be an integer from 1 to %d", MaxValidForSeconds))
			}
			return validateValidity(seconds)
		}
		if n.Tag != "!!str" {
			return invalid("Spec scalar values must be strings")
		}
	default:
		return invalid("Unsupported YAML structure")
	}
	for _, child := range n.Content {
		if err := validateNode(child, depth+1, count, path); err != nil {
			return err
		}
	}
	return nil
}

// This schema has fixed ASCII object keys, arrays, UTF-8 strings and a positive
// safe-integer validity duration. Validated numbers are exact in IEEE 754 double
// precision and below ECMAScript's exponential-notation threshold, so their decimal
// integer spelling is also their RFC 8785 representation. Keep this serializer
// restricted to the validated schema; it is not a general-purpose JCS encoder.
func canonicalValue(out *strings.Builder, value any) {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			canonicalValue(out, k)
			out.WriteByte(':')
			canonicalValue(out, v[k])
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			canonicalValue(out, item)
		}
		out.WriteByte(']')
	case string:
		out.WriteByte('"')
		for _, r := range v {
			switch r {
			case '"', '\\':
				out.WriteByte('\\')
				out.WriteRune(r)
			case '\b':
				out.WriteString("\\b")
			case '\t':
				out.WriteString("\\t")
			case '\n':
				out.WriteString("\\n")
			case '\f':
				out.WriteString("\\f")
			case '\r':
				out.WriteString("\\r")
			default:
				if r < 0x20 {
					fmt.Fprintf(out, "\\u%04x", r)
				} else {
					out.WriteRune(r)
				}
			}
		}
		out.WriteByte('"')
	case json.Number:
		out.WriteString(v.String())
	}
}

func ResolveValidForSeconds(canonical string) (int64, error) {
	var document struct {
		Spec struct {
			ValidForSeconds *int64 `json:"validForSeconds"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(canonical), &document); err != nil {
		return 0, err
	}
	if document.Spec.ValidForSeconds == nil {
		return DefaultValidForSeconds, nil
	}
	if err := validateValidity(*document.Spec.ValidForSeconds); err != nil {
		return 0, err
	}
	return *document.Spec.ValidForSeconds, nil
}
