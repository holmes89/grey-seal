package task

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const schemaURL = "mem://task/output_schema.json"

// compileSchema compiles a JSON Schema given as JSON text. Remote $refs are
// not loaded: the compiler's default loader only reads files, and the
// schema is added as an in-memory resource.
func compileSchema(text string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("schema is not valid JSON: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	sch, err := c.Compile(schemaURL)
	if err != nil {
		return nil, fmt.Errorf("schema does not compile: %w", err)
	}
	return sch, nil
}

// validateReply checks that reply is one JSON value matching sch, and
// returns it compacted.
func validateReply(sch *jsonschema.Schema, reply string) (string, error) {
	text := strings.TrimSpace(stripFence(reply))
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return "", fmt.Errorf("reply is not valid JSON: %w", err)
	}
	if err := sch.Validate(inst); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := compactJSON(&buf, text); err != nil {
		return "", fmt.Errorf("reply is not valid JSON: %w", err)
	}
	return buf.String(), nil
}

// stripFence removes a ```json ... ``` fence some models wrap replies in.
func stripFence(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") {
		return s
	}
	t = strings.TrimPrefix(t, "```")
	if nl := strings.IndexByte(t, '\n'); nl >= 0 {
		t = t[nl+1:]
	}
	return strings.TrimSuffix(strings.TrimSpace(t), "```")
}

// noLoader refuses every external reference.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external schema references are not allowed: %s", url)
}
