package spec

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

//go:embed guardrailspec.schema.json
var documentSchemaJSON string

var documentSchema = compileDocumentSchema()

func compileDocumentSchema() *jsonschema.Schema {
	const location = "urn:open-guardrail:guardrailspec:v1alpha1"
	document, err := jsonschema.UnmarshalJSON(strings.NewReader(documentSchemaJSON))
	if err != nil {
		panic(fmt.Errorf("decode embedded GuardrailSpec schema: %w", err))
	}
	compiler := jsonschema.NewCompiler()
	// All references and the draft meta-schema are embedded. Never load files
	// or remote resources while compiling the document contract.
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	if err := compiler.AddResource(location, document); err != nil {
		panic(fmt.Errorf("register embedded GuardrailSpec schema: %w", err))
	}
	schema, err := compiler.Compile(location)
	if err != nil {
		panic(fmt.Errorf("compile embedded GuardrailSpec schema: %w", err))
	}
	return schema
}

// Schema errors are indexed rather than returned in the validator's traversal
// order. Go interleaves them with semantic checks in the existing public order,
// preserving error messages as well as the accepted documents and their identity.
type structureErrors map[string]bool

func validateStructure(value any) (structureErrors, error) {
	problems := structureErrors{}
	err := documentSchema.Validate(value)
	if err == nil {
		return problems, nil
	}
	var validation *jsonschema.ValidationError
	if !errors.As(err, &validation) || !problems.collect(validation) {
		return nil, invalid("Spec contains unknown fields or incorrect field types")
	}
	return problems, nil
}

func (problems structureErrors) collect(err *jsonschema.ValidationError) bool {
	switch issue := err.ErrorKind.(type) {
	case *kind.Type, *kind.AdditionalProperties:
		// Typed YAML decoding previously rejected these before any content rule.
		return false
	case *kind.Required:
		prefix := strings.Join(err.InstanceLocation, "/")
		if prefix != "" {
			prefix += "/"
		}
		for _, field := range issue.Missing {
			problems[prefix+field] = true
		}
	default:
		if len(err.Causes) == 0 {
			problems[strings.Join(err.InstanceLocation, "/")] = true
		}
	}
	for _, cause := range err.Causes {
		if !problems.collect(cause) {
			return false
		}
	}
	return true
}

func (problems structureErrors) has(path string) bool {
	for {
		if problems[path] {
			return true
		}
		at := strings.LastIndexByte(path, '/')
		if at < 0 {
			return problems[""]
		}
		path = path[:at]
	}
}

func (problems structureErrors) below(path string) bool {
	if problems.has(path) {
		return true
	}
	for candidate := range problems {
		if strings.HasPrefix(candidate, path+"/") {
			return true
		}
	}
	return false
}

func (problems structureErrors) validateText(value, field, path string, maxLength int) error {
	// JSON Schema owns length limits. Unicode whitespace remains a Go semantic
	// rule so strings.TrimSpace keeps exactly the existing definition of blank.
	if problems.has(path) || strings.TrimSpace(value) == "" {
		return invalid(fmt.Sprintf("%s must be non-blank and at most %d characters", field, maxLength))
	}
	return nil
}
