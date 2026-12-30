// Package reference writes the operation reference from the core's operation list. The jig serves it, and
// docs/reference.md is the same text, which make check keeps current.
package reference

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/jescarri/electro-bench/internal/core"
)

const intro = `# Operation reference

Generated from the jig's operations: do not edit. ` + "`make reference`" + ` writes it again, and ` + "`make check`" + ` fails when it is out of date.
The jig serves the same text to token holders: ` + "`jig reference`" + `, or ` + "`GET /v1/reference`" + `.

Every operation is ` + "`POST /v1/ops/<name>`" + ` with a JSON body, and a CLI command: ` + "`board.reset`" + ` is ` + "`jig board reset`" + `, with a flag for each
input field (` + "`_`" + ` becomes ` + "`-`" + `), or the whole input as ` + "`--input '<json>'`" + `. A flag for an object or a list takes JSON, or ` + "`@file`" + `.

Every answer is an observation or a jig error, never both:

    {"ok": true,  "observed": {...}, "at": "<time>", "run": "<id>"}
    {"ok": false, "error": {"code": "...", "reason": "...", "retryable": false}}

Either may also have ` + "`warnings`" + `, a list of texts about the request, such as a secret that is too short to be hidden everywhere.

A jig error says why the jig could not act. It never describes the firmware: what the board did is always an observation.
HTTP statuses and CLI exit codes:

| Answer | HTTP | Exit |
| --- | --- | --- |
| observation | 200 | 0 |
| jig error | 503 (500 for a bug in the jig) | 1 |
| bad input, unknown thing, upload too large | 400, 404, 413 | 2 |
| jig unreachable | | 3 |
| no valid token; refused: the hold, a mode, the chip | 401, 409 | 4 |

**Needs the hold**: only the client holding the jig may use the operation (` + "`jig hold take`" + `; the CLI sends the run ID for you).
**Job**: the operation returns a job at once; ` + "`jig job wait`" + ` gives its result. **Stream**: one JSON object per line until it ends.

**Secrets**: the value of a field marked ` + "`secret`" + ` is replaced by ` + "`[secret]`" + ` in the service log and on the run's timeline, also where it turns
up later in that run. So are the headers Authorization, Proxy-Authorization, Cookie and Set-Cookie of ` + "`wifi.http`" + `, in requests and responses.
Give secrets with ` + "`--input -`" + `, as JSON on standard input: other users of your machine can see the flags of a command. These are **not hidden**:

- a secret of fewer than 4 bytes, outside its own field: the answer has a warning;
- a secret of an earlier run that the board prints again, such as a password it has stored: the jig keeps no secrets after a run;
- a secret in another form, such as hex or base64, whether the board prints it or you give it;
- a secret in the address or the body of a ` + "`wifi.http`" + ` request, unless it was also given as a secret in the run;
- anything in the raw serial log of the run's record, which has what the board printed, unchanged.

Two routes are not operations: ` + "`PUT /v1/bundles`" + ` uploads a bundle (` + "`jig bundle upload`" + `), and ` + "`GET /v1/runs/<id>/record`" + `
downloads a run's record (` + "`jig run record`" + `).
`

// Markdown is the reference for these operations.
func Markdown(ops []*core.Operation) string {
	var b strings.Builder
	b.WriteString(intro)
	groups := map[string][]*core.Operation{}
	var order []string
	for _, o := range ops {
		g, _, _ := strings.Cut(o.Name, ".")
		if groups[g] == nil {
			order = append(order, g)
		}
		groups[g] = append(groups[g], o)
	}
	slices.Sort(order)
	b.WriteString("\n## Contents\n\n")
	for _, g := range order {
		var names []string
		for _, o := range groups[g] {
			names = append(names, fmt.Sprintf("[%s](#%s)", o.Name, strings.ReplaceAll(o.Name, ".", "")))
		}
		fmt.Fprintf(&b, "- **%s**: %s\n", g, strings.Join(names, ", "))
	}
	for _, g := range order {
		fmt.Fprintf(&b, "\n## %s\n", g)
		for _, o := range groups[g] {
			operation(&b, o)
		}
	}
	return b.String()
}

func operation(b *strings.Builder, o *core.Operation) {
	fmt.Fprintf(b, "\n### %s\n\n%s\n\n", o.Name, o.Description)
	var traits []string
	if o.NeedsHold {
		traits = append(traits, "Needs the hold.")
	}
	if o.Job {
		traits = append(traits, "Job.")
	}
	if o.Stream {
		traits = append(traits, "Stream.")
	}
	fmt.Fprintf(b, "`jig %s` · `POST /v1/ops/%s`", strings.Replace(o.Name, ".", " ", 1), o.Name)
	if len(traits) > 0 {
		fmt.Fprintf(b, " · %s", strings.Join(traits, " "))
	}
	b.WriteString("\n")
	if rows := fields(o.Input, "", true); len(rows) > 0 {
		b.WriteString("\nInput:\n\n| Field | Type | | Description |\n| --- | --- | --- | --- |\n")
		for _, r := range rows {
			b.WriteString(r)
		}
	} else {
		b.WriteString("\nNo input.\n")
	}
	if rows := fields(o.Output, "", false); len(rows) > 0 {
		label := "Observed"
		if o.Stream {
			label = "Observed, on each line"
		}
		fmt.Fprintf(b, "\n%s:\n\n| Field | Type | | Description |\n| --- | --- | --- | --- |\n", label)
		for _, r := range rows {
			b.WriteString(r)
		}
	}
}

// fields lists an object's fields as table rows, with nested objects under dotted names.
func fields(s *jsonschema.Schema, prefix string, input bool) []string {
	if s == nil || len(s.Properties) == 0 {
		return nil
	}
	var names []string
	for n := range s.Properties {
		names = append(names, n)
	}
	slices.Sort(names)
	var rows []string
	for _, n := range names {
		p := s.Properties[n]
		mark := ""
		switch {
		case p.WriteOnly:
			mark = "secret"
		case input && slices.Contains(s.Required, n):
			mark = "required"
		}
		desc := strings.ReplaceAll(p.Description, "|", `\|`)
		if len(p.Enum) > 0 {
			var vs []string
			for _, v := range p.Enum {
				vs = append(vs, fmt.Sprint(v))
			}
			if desc != "" {
				desc += ". "
			}
			desc += "One of " + strings.Join(vs, ", ")
		}
		rows = append(rows, fmt.Sprintf("| `%s%s` | %s | %s | %s |\n", prefix, n, typeOf(p), mark, desc))
		inner := p
		suffix := "."
		if typeOf(p) == "list" && p.Items != nil {
			inner, suffix = p.Items, "[]."
		}
		rows = append(rows, fields(inner, prefix+n+suffix, input)...)
	}
	return rows
}

func typeOf(s *jsonschema.Schema) string {
	t := s.Type
	if t == "" {
		for _, x := range s.Types {
			if x != "null" {
				t = x
			}
		}
	}
	switch {
	case s.Format == "date-time":
		return "time"
	case t == "array":
		if s.Items != nil {
			if it := typeOf(s.Items); it != "object" {
				return "list of " + it
			}
		}
		return "list"
	case t == "":
		return "any"
	}
	return t
}
