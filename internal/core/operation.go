package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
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
	tags     map[*jsonschema.Schema]string // the jig struct tags of the fields

	hidesOutput bool // some fields of the output have such a tag
	run         func(ctx context.Context, call *Call, input json.RawMessage) (any, error)
	start       func(ctx context.Context, call *Call, input json.RawMessage) (func(context.Context, *Job) (any, error), error)
	stream      func(ctx context.Context, call *Call, input json.RawMessage, out *Stream) error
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

// observer marks an operation that watches the run until after its end: the end of the run neither stops it nor
// waits for it.
func observer(o *Operation) { o.observer = true }

// always marks a changing operation that goes ahead even if the timeline cannot be written, such as letting go of
// the jig when the disk is full.
func always(o *Operation) { o.always = true }

// Op defines an operation. The schemas come from the field types and their json, jsonschema (description),
// jig:"secret", jig:"headers", jig:"pattern" and enum:"a,b" tags. A field without omitempty is required.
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
	tags := map[*jsonschema.Schema]string{}
	out, err := schemaFor[Out](tags)
	if err != nil {
		panic(fmt.Sprintf("operation %s: output: %v", name, err))
	}
	hidesOutput := len(tags) > 0
	in, err := schemaFor[In](tags)
	if err != nil {
		panic(fmt.Sprintf("operation %s: input: %v", name, err))
	}
	o := Operation{Name: name, Description: description, Input: in, Output: out, tags: tags, hidesOutput: hidesOutput}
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

func schemaFor[T any](tags map[*jsonschema.Schema]string) (*jsonschema.Schema, error) {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: schemaTypes})
	if err != nil {
		return nil, err
	}
	annotate(s, reflect.TypeFor[T](), tags)
	return s, nil
}

// annotate copies the jig's own struct tags into the schema, or into tags when a schema has no place for them.
func annotate(s *jsonschema.Schema, t reflect.Type, tags map[*jsonschema.Schema]string) {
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
		if tag := f.Tag.Get("jig"); tag != "" {
			tags[p] = tag
			p.WriteOnly = tag == tagSecret
		}
		if enum := f.Tag.Get("enum"); enum != "" {
			for _, v := range strings.Split(enum, ",") {
				p.Enum = append(p.Enum, v)
			}
		}
		annotate(p, f.Type, tags)
	}
}

// given is the checked input of an operation.
type given struct {
	shown   map[string]any // as it may be shown: secrets are replaced
	secrets []secret
	parts   []string // names of fields to hide when they have a part of a secret in common
}

// secret is a secret value and the field that it came in, such as secret_headers.X-Key.
type secret struct{ field, value string }

func (g *given) values() []string {
	var list []string
	for _, s := range g.secrets {
		list = append(list, s.value)
	}
	return list
}

// warnings name the secrets that are too short to be hidden elsewhere.
func (g *given) warnings() (list []string) {
	for _, s := range g.secrets {
		if s.value != "" && len(s.value) < minSecret {
			w := fmt.Sprintf("%s is a secret of fewer than %d bytes: it is hidden in this field, but not hidden where it turns up elsewhere, "+
				"such as in the serial output or an error.", s.field, minSecret)
			if !slices.Contains(list, w) {
				list = append(list, w)
			}
		}
	}
	return list
}

// hideParts replaces the fields that would show a part of a secret of the run.
func (g *given) hideParts(secrets []string) {
	for _, name := range g.parts {
		if text, ok := g.shown[name].(string); ok && shares(text, secrets) {
			g.shown[name] = redacted
		}
	}
}

// check validates raw input.
func (o *Operation) check(raw json.RawMessage) (*given, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, BadInput("The input is not valid JSON: %v", err)
	}
	if dec.More() {
		return nil, BadInput("The input has more than one JSON value.")
	}
	var plain any
	if err := json.Unmarshal(raw, &plain); err != nil {
		return nil, BadInput("The input is not valid JSON: %v", err)
	}
	if err := o.resolved.Validate(plain); err != nil {
		return nil, BadInput("%v", err)
	}
	g := &given{}
	g.shown = o.redact(o.Input, "", v, &g.secrets).(map[string]any)
	for name, p := range o.Input.Properties {
		if o.tags[p] == tagPattern {
			g.parts = append(g.parts, name)
		}
	}
	return g, nil
}

// Values of the jig struct tag.
const (
	tagSecret  = "secret"  // the value, or every value of a map, is a secret
	tagHeaders = "headers" // HTTP headers, some of which are always secret
	tagPattern = "pattern" // hidden on the timeline when it has a part of a secret in it
)

// loginHeaders are always hidden. The value says whether what follows the scheme is a secret by itself.
var loginHeaders = map[string]bool{"authorization": true, "proxy-authorization": true, "cookie": false, "set-cookie": false}

// redact returns a value as it may be shown, and adds the secrets in it to the list.
func (o *Operation) redact(s *jsonschema.Schema, field string, v any, secrets *[]secret) any {
	if s == nil {
		return v
	}
	switch o.tags[s] {
	case tagSecret:
		return hideAll(field, v, secrets)
	case tagHeaders:
		if headers, ok := v.(map[string]any); ok {
			out := make(map[string]any, len(headers))
			for name, value := range headers {
				if out[name] = value; isLogin(name) {
					out[name] = hideAll(field+"."+name, value, secrets)
				}
			}
			return out
		}
	}
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			p := s.Properties[k]
			if p == nil {
				p = s.AdditionalProperties
			}
			out[k] = o.redact(p, strings.TrimPrefix(field+"."+k, "."), e, secrets)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = o.redact(s.Items, fmt.Sprintf("%s[%d]", field, i), e, secrets)
		}
		return out
	}
	return v
}

func isLogin(header string) bool {
	_, login := loginHeaders[strings.ToLower(header)]
	return login
}

// hideAll hides a secret field. Of a map the names are still shown.
func hideAll(field string, v any, secrets *[]secret) any {
	switch v := v.(type) {
	case string:
		*secrets = append(*secrets, secret{field, v})
		if loginHeaders[strings.ToLower(field[strings.LastIndex(field, ".")+1:])] {
			if _, credential, ok := strings.Cut(strings.TrimSpace(v), " "); ok {
				*secrets = append(*secrets, secret{field, strings.TrimSpace(credential)})
			}
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = hideAll(field+"."+k, e, secrets)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = hideAll(field, e, secrets)
		}
		return out
	}
	return redacted
}

// TimelineForm is implemented by an observation that is not shown on the timeline as the caller gets it, because it
// can hold a part of one of the run's secrets.
type TimelineForm interface{ OnTimeline(secrets []string) any }

// recordedForm is an observation as it goes on the timeline.
func (o *Operation) recordedForm(observed any, secrets []string) any {
	if f, ok := observed.(TimelineForm); ok {
		observed = f.OnTimeline(secrets)
	}
	if !o.hidesOutput {
		return observed
	}
	b, err := json.Marshal(observed)
	if err != nil {
		return nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	return o.redact(o.Output, "", v, &[]secret{})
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
