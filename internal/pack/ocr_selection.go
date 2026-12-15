package pack

import (
	"encoding/json"
	"errors"
	"os"
)

// OCRSelection contains technical file selection only. Natural-language rules
// always come from the frozen Spec, never this compatibility input.
type OCRSelection struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

func ReadOCRSelection(repo string) (OCRSelection, error) {
	var selection OCRSelection
	data, err := ReadProjectFile(repo, ".opencodereview/rule.json")
	if errors.Is(err, os.ErrNotExist) {
		return selection, nil
	}
	if err != nil {
		return selection, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil || json.Unmarshal(data, &selection) != nil {
		return selection, errors.New("OCR selection configuration must be a JSON object with include/exclude string arrays")
	}
	return selection, nil
}
