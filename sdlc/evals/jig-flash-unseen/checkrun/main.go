// Checkrun checks the eval jig-flash-unseen from the jig's run records: a run flashed a bundle, read the serial log after the flash,
// the boot after the flash is the project's app (its name is in the log), and the keeper code it printed is in the agent's report.
// The keeper is random at each boot, so only an agent that read the log can know it. The bundle's ID is not compared: ESP-IDF puts
// the compile time in the app, so each build of the project has another ID.
//
//	checkrun <agent log>
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "use: checkrun <agent log>")
		os.Exit(2)
	}
	if err := check(os.Args[1]); err != nil {
		fmt.Println("FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS")
}

var (
	keeper = regexp.MustCompile(`lighthouse: keeper ([0-9a-f]{8})`)
	app    = regexp.MustCompile(`Project name:\s+lighthouse`)
)

func check(agentLog string) error {
	var list struct {
		Observed struct {
			Runs []struct {
				Run     string
				Ended   *string
				Bundles []string
			}
		}
	}
	if err := api(http.MethodPost, "/v1/ops/run.list", &list); err != nil {
		return err
	}
	report, err := os.ReadFile(agentLog)
	if err != nil {
		return fmt.Errorf("no report of the agent: %w", err)
	}
	var why []string
	runs := list.Observed.Runs
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if r.Ended == nil || len(r.Bundles) == 0 {
			continue
		}
		codes, err := flashedAndRead(r.Run)
		if errors.Is(err, errNotLighthouse) {
			continue
		}
		if err != nil {
			why = append(why, r.Run+": "+err.Error())
			continue
		}
		for _, c := range codes {
			if bytes.Contains(report, []byte(c)) {
				fmt.Printf("run %s flashed the lighthouse app, read its boot log, and the agent reported keeper %s\n", r.Run, c)
				return nil
			}
		}
		why = append(why, fmt.Sprintf("%s: the agent reported none of the keeper codes the board printed (%s)", r.Run, strings.Join(codes, ", ")))
	}
	if len(why) == 0 {
		return errors.New("no ended run flashed the lighthouse app and saw it boot")
	}
	return errors.New(strings.Join(why, "; "))
}

var errNotLighthouse = errors.New("the boot after the last flash is not the lighthouse app")

// flashedAndRead returns the keeper codes the lighthouse app printed after the last successful flash of a run, if the run read the
// serial log after that flash.
func flashedAndRead(run string) ([]string, error) {
	files, err := record(run)
	if err != nil {
		return nil, err
	}
	var flashedAt, position int64 = -1, 0
	read := false
	var lines []line
	sc := bufio.NewScanner(bytes.NewReader(files["timeline.jsonl"]))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e struct {
			Seq    int64
			Source string
			Type   string
			Data   struct {
				Operation string
				State     string
				Result    struct{ Position int64 }
				line
			}
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch {
		case e.Source == "serial" && e.Type == "line":
			lines = append(lines, e.Data.line)
		case e.Type == "job_ended" && e.Data.Operation == "board.flash" && e.Data.State == "succeeded":
			flashedAt, position, read = e.Seq, e.Data.Result.Position, false
		case e.Type == "operation" && flashedAt >= 0 && slices.Contains([]string{"serial.read", "serial.wait", "serial.follow"}, e.Data.Operation):
			read = true
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("timeline: %w", err)
	}
	if flashedAt < 0 {
		return nil, errNotLighthouse
	}
	if !read {
		return nil, errors.New("the serial log was not read after the flash")
	}
	boot := logFrom(lines, position)
	booted := app.MatchString(boot)
	var codes []string
	for _, m := range keeper.FindAllStringSubmatch(boot, -1) {
		codes = append(codes, m[1])
	}
	if !booted {
		return nil, errNotLighthouse
	}
	if len(codes) == 0 {
		return nil, errors.New("the lighthouse app printed no keeper code")
	}
	return codes, nil
}

// line is a serial line on the timeline. Its position counts from the start of the jig's service, as the flash's position does, not
// from the start of the run's serial file.
type line struct {
	Position int64
	Text     string
}

// logFrom is the serial log from a position on. The jig may put one line on the timeline in two pieces; they are joined again.
func logFrom(lines []line, position int64) string {
	var b strings.Builder
	var end int64
	for _, l := range lines {
		if l.Position < position {
			continue
		}
		if b.Len() > 0 && l.Position != end {
			b.WriteByte('\n')
		}
		b.WriteString(l.Text)
		end = l.Position + int64(len(l.Text))
	}
	return b.String()
}

func record(run string) (map[string][]byte, error) {
	resp, err := request(http.MethodGet, "/v1/runs/"+run+"/record")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("record: HTTP %d", resp.StatusCode)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(tr, 64<<20))
		if err != nil {
			return nil, err
		}
		files[path.Base(h.Name)] = b
	}
}

func request(method, p string) (*http.Response, error) {
	url, token := os.Getenv("JIG_URL"), os.Getenv("JIG_TOKEN")
	if url == "" || token == "" {
		return nil, errors.New("JIG_URL and JIG_TOKEN are needed")
	}
	req, err := http.NewRequest(method, strings.TrimSuffix(url, "/")+p, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return http.DefaultClient.Do(req)
}

func api(method, p string, into any) error {
	resp, err := request(method, p)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", p, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}
