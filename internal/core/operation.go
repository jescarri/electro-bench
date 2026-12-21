package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// Operation is one action the jig offers. HTTP routes, CLI commands and the reference come from it.
type Operation struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Input       *jsonschema.Schema `json:"input"`
	Output      *jsonschema.Schema `json:"output"`
	NeedsHold   bool               `json:"needs_hold"`
	Stream      bool               `json:"stream,omitempty"`
	Job         bool               `json:"job,omitempty"` // it returns a job at once; job.wait has the result

	recorded bool // see Recorded
	observer bool // see observer
	always   bool // see always
	resolved *jsonschema.Resolved
	run      func(ctx context.Context, call *Call, input json.RawMessage) (any, error)
	start    func(ctx context.Context, call *Call, input json.RawMessage) (func(context.Context, *Job) (any, error), error)
	stream   func(ctx context.Context, call *Call, input json.RawMessage, out *Stream) error
}

// Call is what an operation knows about the request that started it.
type Call struct {
	Client string // name of the token
	RunID  string // run ID the client sent; not checked for operations that need no hold
}

// Need is an option for an operation.
type Need func(*Operation)

// Hold marks an operation that changes something, so only the client holding the jig may use it.
func Hold(o *Operation) { o.NeedsHold = true }

// Recorded marks an operation that only returns what the run's record holds already, such as the serial log.
// Its observation is not repeated on the timeline.
func Recorded(o *Operation) { o.recorded = true }

// observer marks an operation that watches the run from outside: it does not end with the run, and does not
// keep the hold while it goes on.
func observer(o *Operation) { o.observer = true }

// always marks a changing operation that goes ahead even if the timeline cannot be written, such as letting go of
// the jig when the disk is full.
func always(o *Operation) { o.always = true }

// Op defines an operation. The schemas come from the field types and their json, jsonschema (description),
// jig:"secret" and enum:"a,b" tags. A field without omitempty is required.
func Op[In, Out any](name, description string, fn func(context.Context, *Call, In) (Out, error), needs ...Need) Operation {
	o := describe[In, Out](name, description, needs)
	o.run = func(ctx context.Context, call *Call, raw json.RawMessage) (any, error) {
		in, err := decode[In](raw)
		if err != nil {
			return nil, err
		}
		return fn(ctx, call, in)
	}
	return o
}

// StreamOp defines an operation that reports many observations while it runs.
func StreamOp[In, Out any](name, description string, fn func(context.Context, *Call, In, func(Out) error) error, needs ...Need) Operation {
	o := describe[In, Out](name, description, needs)
	o.Stream = true
	o.stream = func(ctx context.Context, call *Call, raw json.RawMessage, out *Stream) error {
		in, err := decode[In](raw)
		if err != nil {
			return err
		}
		return fn(ctx, call, in, func(v Out) error { return out.send(v) })
	}
	return o
}

func decode[In any](raw json.RawMessage) (In, error) {
	var in In
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, BadInput("%v", err)
	}
	return in, nil
}

var operationName = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*(-[a-z0-9]+)*)?$`)

func describe[In, Out any](name, description string, needs []Need) Operation {
	in, err := schemaFor[In]()
	if err != nil {
		panic(fmt.Sprintf("operation %s: input: %v", name, err))
	}
	out, err := schemaFor[Out]()
	if err != nil {
		panic(fmt.Sprintf("operation %s: output: %v", name, err))
	}
	o := Operation{Name: name, Description: description, Input: in, Output: out}
	if o.resolved, err = in.Resolve(nil); err != nil {
		panic(fmt.Sprintf("operation %s: input: %v", name, err))
	}
	for _, need := range needs {
		need(&o)
	}
	return o
}

var schemaTypes = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[Time]():            {Type: "string", Format: "date-time"},
	reflect.TypeFor[json.RawMessage](): {},
}

func schemaFor[T any]() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: schemaTypes})
	if err != nil {
		return nil, err
	}
	annotate(s, reflect.TypeFor[T]())
	return s, nil
}

// annotate copies the jig's own struct tags into the schema.
func annotate(s *jsonschema.Schema, t reflect.Type) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		if t.Kind() == reflect.Slice && s.Items != nil {
			s = s.Items
		}
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || s.Properties == nil {
		return
	}
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		p := s.Properties[name]
		if p == nil {
			continue
		}
		if f.Tag.Get("jig") == "secret" {
			p.WriteOnly = true
		}
		if enum := f.Tag.Get("enum"); enum != "" {
			for _, v := range strings.Split(enum, ",") {
				p.Enum = append(p.Enum, v)
			}
		}
		annotate(p, f.Type)
	}
}

const redacted = "[secret]"

// check validates raw input. It returns the input as it may be shown (secret fields replaced) and the secret values.
func (o *Operation) check(raw json.RawMessage) (shown map[string]any, secrets []string, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, nil, BadInput("The input is not valid JSON: %v", err)
	}
	if dec.More() {
		return nil, nil, BadInput("The input has more than one JSON value.")
	}
	var plain any
	if err := json.Unmarshal(raw, &plain); err != nil {
		return nil, nil, BadInput("The input is not valid JSON: %v", err)
	}
	if err := o.resolved.Validate(plain); err != nil {
		return nil, nil, BadInput("%v", err)
	}
	return redact(o.Input, v, &secrets).(map[string]any), secrets, nil
}

func redact(s *jsonschema.Schema, v any, secrets *[]string) any {
	if s == nil {
		return v
	}
	if s.WriteOnly {
		if str, ok := v.(string); ok {
			*secrets = append(*secrets, str)
		}
		return redacted
	}
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			p := s.Properties[k]
			if p == nil {
				p = s.AdditionalProperties
			}
			out[k] = redact(p, e, secrets)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = redact(s.Items, e, secrets)
		}
		return out
	}
	return v
}

// Stream carries the observations of a running stream operation to one client.
type Stream struct {
	clock Clock
	run   string
	write func(Result) error
}

func (s *Stream) send(v any) error {
	at := Time{s.clock.Now()}
	return s.write(Result{OK: true, Observed: v, At: &at, Run: s.run})
}
