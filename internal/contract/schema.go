package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/duc256/infraforge/contracts"
)

var schemas = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	out := map[string]*jsonschema.Schema{}
	for name, raw := range map[string][]byte{
		"experiment": contracts.ExperimentSchema,
		"result":     contracts.ResultSchema,
	} {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("embedded %s schema: %w", name, err)
		}
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		url := "infraforge:///" + name + ".schema.json"
		if err := c.AddResource(url, doc); err != nil {
			return nil, fmt.Errorf("embedded %s schema: %w", name, err)
		}
		s, err := c.Compile(url)
		if err != nil {
			return nil, fmt.Errorf("embedded %s schema: %w", name, err)
		}
		out[name] = s
	}
	return out, nil
})

// DecodeExperiment strictly decodes data, validates it against the experiment
// schema and stores it in dst.
func DecodeExperiment(data []byte, dst any) error { return decode("experiment", data, dst) }

// DecodeResult strictly decodes data, validates it against the result schema
// and stores it in dst.
func DecodeResult(data []byte, dst any) error { return decode("result", data, dst) }

func decode(name string, data []byte, dst any) error {
	doc, err := DecodeStrict(data)
	if err != nil {
		return err
	}
	all, err := schemas()
	if err != nil {
		return err
	}
	if err := all[name].Validate(doc); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return errors.New(strings.Join(leafMessages(ve), "\n"))
		}
		return err
	}
	normalized, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return json.Unmarshal(normalized, dst)
}

// leafMessages flattens a schema error to one readable line per violation.
func leafMessages(ve *jsonschema.ValidationError) []string {
	p := message.NewPrinter(language.English)
	seen := map[string]bool{}
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			seen["$"+dotted(e.InstanceLocation)+": "+e.ErrorKind.LocalizedString(p)] = true
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func dotted(path []string) string {
	if len(path) == 0 {
		return ""
	}
	return "." + strings.Join(path, ".")
}
