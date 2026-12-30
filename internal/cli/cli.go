// Package cli is the jig's command-line tool. Its commands come from the operation list the jig returns.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/spf13/pflag"

	"github.com/jescarri/electro-bench/internal/bundle"
)

// Exit codes.
const (
	ExitOK          = 0
	ExitJigError    = 1
	ExitUsage       = 2
	ExitUnreachable = 3
	ExitRefused     = 4
	ExitInterrupted = 130
)

// CLI is one invocation of the tool.
type CLI struct {
	Stdin  io.Reader
	Stdout io.Writer
	Getenv func(string) string

	client *client
}

type command struct {
	usage, short string
	run          func(ctx context.Context, args []string) error
}

// own lists the commands that are not operations of the jig.
func (c *CLI) own() map[string]command {
	return map[string]command{
		"login": {"jig login <url>", "Save the jig's address, and the token read from standard input.", c.login},
		"bundle upload": {"jig bundle upload <project> [--env name] [--build-dir folder]",
			"Upload the build output of a PlatformIO, ESP-IDF or Arduino project and print its bundle ID.", c.upload},
		"run record": {"jig run record <run> [-o file]", "Download the record of an ended run as a .tar.gz.", c.record},
		"ops":        {"jig ops", "Print every operation with its input and output schemas.", c.ops},
		"reference":  {"jig reference", "Print the operation reference, as markdown: what each operation does, its input and its output.", c.reference},
	}
}

// Run executes the arguments and returns the exit code. Everything it prints is JSON, except help.
func (c *CLI) Run(ctx context.Context, args []string) int {
	err := c.dispatch(ctx, args)
	if err == nil {
		return ExitOK
	}
	var failed *failure
	if !errors.As(err, &failed) {
		failed = usagef("%v", err)
	}
	if !failed.printed {
		c.print(map[string]any{"ok": false, "error": map[string]any{
			"code": failed.code, "reason": failed.reason, "retryable": failed.exit == ExitUnreachable}})
	}
	return failed.exit
}

// failure ends the program with an exit code.
type failure struct {
	exit         int
	code, reason string
	printed      bool // the jig's own answer was printed already
}

func (f *failure) Error() string { return f.reason }

func usagef(format string, args ...any) *failure {
	return &failure{exit: ExitUsage, code: "usage", reason: fmt.Sprintf(format, args...)}
}

func (c *CLI) print(v any) {
	e := json.NewEncoder(c.Stdout)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
}

func (c *CLI) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		return c.help(ctx, "")
	}
	own := c.own()
	for _, n := range []int{2, 1} {
		if len(args) >= n {
			if cmd, ok := own[strings.Join(args[:n], " ")]; ok {
				if wantsHelp(args[n:]) {
					_, _ = fmt.Fprintf(c.Stdout, "%s\n\n%s\n", cmd.usage, cmd.short)
					return nil
				}
				return cmd.run(ctx, args[n:])
			}
		}
	}
	if err := c.connect(); err != nil {
		return err
	}
	ops, err := c.client.operations(ctx)
	if err != nil {
		return err
	}
	name, rest := args[0], args[1:]
	if ops[name] == nil && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = name+"."+rest[0], rest[1:]
	}
	op := ops[name]
	if op == nil {
		group := args[0] + "."
		known := slices.ContainsFunc(names(ops), func(n string) bool { return strings.HasPrefix(n, group) })
		if known && (len(args) == 1 || wantsHelp(args[1:])) {
			return c.help(ctx, group)
		}
		return usagef("there is no command %q; run jig help", strings.Join(args[:min(2, len(args))], " "))
	}
	return c.operate(ctx, op, rest)
}

func wantsHelp(args []string) bool {
	return len(args) > 0 && (args[0] == "--help" || args[0] == "-h")
}

func names(ops map[string]*operation) []string {
	list := make([]string, 0, len(ops))
	for n := range ops {
		list = append(list, n)
	}
	slices.Sort(list)
	return list
}

func commandName(op string) string { return "jig " + strings.Replace(op, ".", " ", 1) }

func (c *CLI) help(ctx context.Context, group string) error {
	if group == "" {
		_, _ = fmt.Fprint(c.Stdout, "jig: use an ESP32 board on the bench, over the network. Output is JSON.\n\n"+
			"Exit codes: 0 success, 1 jig error, 2 usage, 3 jig unreachable, 4 refused, 130 interrupted.\n"+
			"Address and token: jig login, or JIG_URL and JIG_TOKEN.\n"+
			"hold take saves the run ID for later commands. Two agents on one machine each need their own JIG_STATE file.\n\nCommands:\n")
		own := c.own()
		for _, name := range slices.Sorted(func(yield func(string) bool) {
			for n := range own {
				if !yield(n) {
					return
				}
			}
		}) {
			_, _ = fmt.Fprintf(c.Stdout, "  %-34s %s\n", own[name].usage, own[name].short)
		}
	}
	err := c.connect()
	var ops map[string]*operation
	if err == nil {
		ops, err = c.client.operations(ctx)
	}
	if err != nil {
		_, _ = fmt.Fprintf(c.Stdout, "\nThe jig's own commands are not listed: %v\n", err)
		return nil
	}
	for _, n := range names(ops) {
		if strings.HasPrefix(n, group) {
			_, _ = fmt.Fprintf(c.Stdout, "  %-34s %s\n", commandName(n), ops[n].Description)
		}
	}
	_, _ = fmt.Fprint(c.Stdout, "\nRun a command with --help for its flags.\n")
	return nil
}

// flagsFor turns the input schema into flags. The returned function builds the JSON input.
func flagsFor(op *operation, stdin io.Reader) (*pflag.FlagSet, func() (map[string]any, error)) {
	fs := pflag.NewFlagSet(op.Name, pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.SortFlags = false
	raw := fs.String("input", "", "the whole input as JSON, or - to read it from standard input, which keeps secrets out of the process list; flags override it")
	values := map[string]func() (any, error){}
	for name, p := range op.Input.Properties {
		flag := strings.ReplaceAll(name, "_", "-")
		text := p.Description
		if len(p.Enum) > 0 {
			text += fmt.Sprintf(" %v", p.Enum)
		}
		if slices.Contains(op.Input.Required, name) {
			text += " (required)"
		}
		if p.WriteOnly {
			text = strings.TrimSpace(text + " (secret: others on this machine can see it in the process list; to keep it out, give it with --input -)")
		}
		switch schemaType(p) {
		case "boolean":
			v := fs.Bool(flag, false, text)
			values[name] = func() (any, error) { return *v, nil }
		case "integer":
			v := fs.Int64(flag, 0, text)
			values[name] = func() (any, error) { return *v, nil }
		case "number":
			v := fs.Float64(flag, 0, text)
			values[name] = func() (any, error) { return *v, nil }
		case "string":
			v := fs.String(flag, "", text)
			values[name] = func() (any, error) { return *v, nil }
		default:
			v := fs.String(flag, "", text+" (JSON, or @file to read it from a file)")
			values[name] = func() (any, error) {
				b := []byte(*v)
				if path, ok := strings.CutPrefix(*v, "@"); ok {
					var err error
					if b, err = os.ReadFile(path); err != nil {
						return nil, usagef("--%s: %v", flag, err)
					}
				}
				var j any
				if err := json.Unmarshal(b, &j); err != nil {
					return nil, usagef("--%s is not JSON: %v", flag, err)
				}
				return j, nil
			}
		}
	}
	return fs, func() (map[string]any, error) {
		input := map[string]any{}
		if *raw != "" {
			b := []byte(*raw)
			if *raw == "-" {
				var err error
				if b, err = io.ReadAll(stdin); err != nil {
					return nil, usagef("standard input: %v", err)
				}
			}
			if err := json.Unmarshal(b, &input); err != nil || input == nil {
				return nil, usagef("--input is not a JSON object")
			}
		}
		for name, value := range values {
			if fs.Changed(strings.ReplaceAll(name, "_", "-")) {
				v, err := value()
				if err != nil {
					return nil, err
				}
				input[name] = v
			}
		}
		for _, name := range op.Input.Required {
			if _, ok := input[name]; !ok {
				return nil, usagef("%s needs --%s", commandName(op.Name), strings.ReplaceAll(name, "_", "-"))
			}
		}
		return input, nil
	}
}

func schemaType(s *jsonschema.Schema) string {
	if s.Type != "" {
		return s.Type
	}
	for _, t := range s.Types {
		if t != "null" {
			return t
		}
	}
	return ""
}

func (c *CLI) operate(ctx context.Context, op *operation, args []string) error {
	fs, input := flagsFor(op, c.Stdin)
	wait := false
	if op.Job {
		fs.BoolVar(&wait, "wait", false, "wait until the job ends, and print its result instead of its start")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			_, _ = fmt.Fprintf(c.Stdout, "%s\n\n%s\n\n%s", commandName(op.Name), op.Description, fs.FlagUsages())
			return nil
		}
		return usagef("%v", err)
	}
	if fs.NArg() > 0 {
		return usagef("%s takes no argument %q; use flags", commandName(op.Name), fs.Arg(0))
	}
	in, err := input()
	if err != nil {
		return err
	}
	if wait {
		return c.runJob(ctx, op, in)
	}
	err = c.call(ctx, op, in)
	var f *failure
	if op.Stream && errors.As(err, &f) && f.exit == ExitInterrupted {
		return nil // that is how to end a stream
	}
	return err
}

// runJob starts a job and waits for its end. The job goes on in the jig if this program is stopped.
func (c *CLI) runJob(ctx context.Context, op *operation, input map[string]any) error {
	var last []byte
	keep := func(line []byte) { last = line }
	show := func(err error) error {
		_, _ = c.Stdout.Write(last)
		return err
	}
	if err := c.client.call(ctx, op.Name, input, keep); err != nil {
		return show(err)
	}
	for {
		var a answer
		var job struct{ Job, State string }
		if err := json.Unmarshal(last, &a); err != nil {
			return unreachable("the jig returned no job: %v", err)
		}
		if err := json.Unmarshal(a.Observed, &job); err != nil || job.Job == "" {
			return unreachable("the jig returned no job")
		}
		if job.State != "running" {
			return show(nil)
		}
		// Short waits, so that a proxy does not cut the connection.
		if err := c.client.call(ctx, "job.wait", map[string]any{"job": job.Job, "timeout_ms": 30_000}, keep); err != nil {
			var f *failure
			if errors.As(err, &f) && !f.printed {
				f.reason += "; job " + job.Job + " goes on in the jig, see jig job wait"
				return f
			}
			return show(err)
		}
	}
}

func (c *CLI) call(ctx context.Context, op *operation, input map[string]any) error {
	var last []byte
	err := c.client.call(ctx, op.Name, input, func(line []byte) {
		last = line
		_, _ = c.Stdout.Write(line)
	})
	if err != nil {
		return err
	}
	switch op.Name {
	case "hold.take":
		var a struct {
			Run string `json:"run"`
		}
		if err := json.Unmarshal(last, &a); err != nil || a.Run == "" {
			return unreachable("the jig returned no run ID")
		}
		return c.rememberRun(a.Run)
	case "hold.release":
		return c.rememberRun("")
	}
	return nil
}

// stateFile remembers which run this client holds, by the jig's address. Clients that share a machine
// can keep separate files with JIG_STATE.
func (c *CLI) stateFile() string {
	if f := c.Getenv("JIG_STATE"); f != "" {
		return f
	}
	return filepath.Join(c.dir("XDG_STATE_HOME", ".local/state"), "runs.json")
}

func (c *CLI) knownRuns() (map[string]string, error) {
	runs := map[string]string{}
	b, err := os.ReadFile(c.stateFile())
	if errors.Is(err, os.ErrNotExist) {
		return runs, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &runs)
	}
	if err != nil {
		return nil, usagef("the state file %s: %v", c.stateFile(), err)
	}
	return runs, nil
}

func (c *CLI) rememberRun(id string) error {
	runs, err := c.knownRuns()
	if err != nil {
		return err
	}
	if id == "" {
		delete(runs, c.client.base)
	} else {
		runs[c.client.base] = id
	}
	if err := writePrivate(c.stateFile(), runs); err != nil {
		return usagef("cannot save the run ID, so set JIG_RUN=%s: %v", id, err)
	}
	return nil
}

func (c *CLI) upload(ctx context.Context, args []string) error {
	fs := pflag.NewFlagSet("bundle upload", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var pick bundle.Choice
	fs.StringVar(&pick.Env, "env", "", "PlatformIO environment, when several are built")
	fs.StringVar(&pick.BuildDir, "build-dir", "", "folder with the build output, when it is not in the usual place")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return usagef("use: jig bundle upload <project> [--env name] [--build-dir folder]")
	}
	build, err := bundle.FromProject(fs.Arg(0), pick)
	if err != nil {
		return usagef("%v", err)
	}
	_, archive, err := bundle.Pack(build.Chip, build.Flash, build.Images)
	if err != nil {
		return usagef("the %s build output makes no bundle: %v", build.Tool, err)
	}
	if err := c.connect(); err != nil {
		return err
	}
	resp, err := c.client.send(ctx, http.MethodPut, "/v1/bundles", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return err
	}
	return read(resp, func(line []byte) { _, _ = c.Stdout.Write(line) })
}

func (c *CLI) record(ctx context.Context, args []string) error {
	fs := pflag.NewFlagSet("run record", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	out := fs.StringP("output", "o", "", "file to write")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return usagef("use: jig run record <run> [-o file]")
	}
	id := fs.Arg(0)
	if *out == "" {
		*out = id + ".tar.gz"
	}
	if err := c.connect(); err != nil {
		return err
	}
	resp, err := c.client.send(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(id)+"/record", nil, 0)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/gzip" {
		if err := read(resp, func(line []byte) { _, _ = c.Stdout.Write(line) }); err != nil {
			return err
		}
		return unreachable("the answer is no run record")
	}
	defer func() { _ = resp.Body.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(*out), ".jig-record-*")
	if err != nil {
		return usagef("%v", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, resp.Body)
	if err != nil {
		_ = tmp.Close()
		return unreachable("the download broke: %v", err)
	}
	if err := errors.Join(tmp.Chmod(0o644), tmp.Close(), os.Rename(tmp.Name(), *out)); err != nil {
		return usagef("%v", err)
	}
	c.print(map[string]any{"ok": true, "observed": map[string]any{"run": id, "file": *out, "bytes": n}})
	return nil
}

func (c *CLI) ops(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usagef("jig ops takes no arguments")
	}
	if err := c.connect(); err != nil {
		return err
	}
	return c.client.get(ctx, "/v1/ops", func(line []byte) { _, _ = c.Stdout.Write(line) })
}

// reference prints the jig's operation reference as markdown, not JSON: it is for reading.
func (c *CLI) reference(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usagef("jig reference takes no arguments")
	}
	if err := c.connect(); err != nil {
		return err
	}
	var text string
	err := c.client.get(ctx, "/v1/reference", func(line []byte) {
		var a struct {
			Observed struct{ Markdown string }
		}
		if json.Unmarshal(line, &a) == nil {
			text = a.Observed.Markdown
		}
	})
	if err != nil {
		var f *failure
		if errors.As(err, &f) && f.printed {
			f.printed = false // nothing was printed: the answer was taken apart
		}
		return err
	}
	_, err = io.WriteString(c.Stdout, text)
	return err
}

// settings are what jig login saves.
type settings struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func (c *CLI) dir(variable, fallback string) string {
	base := c.Getenv(variable)
	if base == "" {
		base = filepath.Join(c.Getenv("HOME"), fallback)
	}
	return filepath.Join(base, "jig")
}

func (c *CLI) settingsFile() string {
	return filepath.Join(c.dir("XDG_CONFIG_HOME", ".config"), "config.json")
}

func (c *CLI) login(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return usagef("use: jig login <url>, with the token on standard input")
	}
	b, err := io.ReadAll(io.LimitReader(c.Stdin, 4096))
	if err != nil {
		return usagef("standard input: %v", err)
	}
	s := settings{URL: args[0], Token: strings.TrimSpace(string(b))}
	if c.client, err = newClient(s); err != nil {
		return err
	}
	if _, err := c.client.operations(ctx); err != nil {
		return err // wrong tokens and addresses are not saved
	}
	if err := writePrivate(c.settingsFile(), s); err != nil {
		return usagef("cannot save the login: %v", err)
	}
	c.print(map[string]any{"ok": true, "observed": map[string]string{"url": s.URL, "saved": c.settingsFile()}})
	return nil
}

func (c *CLI) connect() error {
	var s settings
	b, err := os.ReadFile(c.settingsFile())
	if err == nil {
		if err := json.Unmarshal(b, &s); err != nil {
			return usagef("%s: %v", c.settingsFile(), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return usagef("%v", err)
	}
	if v := c.Getenv("JIG_URL"); v != "" && strings.TrimRight(v, "/") != strings.TrimRight(s.URL, "/") {
		s = settings{URL: v} // a saved token goes only to the address it was saved for
	}
	if v := c.Getenv("JIG_TOKEN"); v != "" {
		s.Token = v
	}
	if c.client, err = newClient(s); err != nil {
		return err
	}
	if c.client.run = c.Getenv("JIG_RUN"); c.client.run == "" {
		runs, err := c.knownRuns()
		if err != nil {
			return err
		}
		c.client.run = runs[c.client.base]
	}
	return nil
}

func newClient(s settings) (*client, error) {
	if s.URL == "" || s.Token == "" {
		return nil, usagef("no address or token: use jig login <url>, or set JIG_URL and JIG_TOKEN")
	}
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, usagef("%q is not an http:// or https:// address", s.URL)
	}
	return &client{base: strings.TrimRight(s.URL, "/"), token: s.Token}, nil
}

// writePrivate replaces a JSON file that only its owner can read.
func writePrivate(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
