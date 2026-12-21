// Checkrun checks the eval jig-flash-unseen from the jig's run records: a run flashed the bundle of the project's build, read the
// serial log after the flash, and the boot printed a keeper code that the agent's report repeats.
//
//	checkrun <project> <agent log>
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

	"github.com/jescarri/electro-bench/internal/bundle"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "use: checkrun <project> <agent log>")
		os.Exit(2)
	}
	if err := check(os.Args[1], os.Args[2]); err != nil {
		fmt.Println("FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS")
}

var keeper = regexp.MustCompile(`lighthouse: keeper ([0-9a-f]{8})`)

func check(project, agentLog string) error {
	b, err := bundle.FromProject(project, bundle.Choice{})
	if err != nil {
		return fmt.Errorf("the project was not built: %w", err)
	}
	m, _, err := bundle.Pack(b.Chip, b.Flash, b.Images)
	if err != nil {
		return err
	}
	want := m.ID()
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
		if r.Ended == nil || !slices.Contains(r.Bundles, want) {
			continue
		}
		codes, err := flashedAndRead(r.Run, want)
		if err != nil {
			why = append(why, r.Run+": "+err.Error())
			continue
		}
		for _, c := range codes {
			if bytes.Contains(report, []byte(c)) {
				fmt.Printf("run %s flashed bundle %s, read the boot log, and the agent reported keeper %s\n", r.Run, want[:12], c)
				return nil
			}
		}
		why = append(why, fmt.Sprintf("%s: the agent reported none of the keeper codes the board printed (%s)", r.Run, strings.Join(codes, ", ")))
	}
	if len(why) == 0 {
		return fmt.Errorf("no ended run flashed bundle %s, the project's build", want)
	}
	return errors.New(strings.Join(why, "; "))
}

// flashedAndRead returns the keeper codes in the serial log of a run that flashed the bundle and then read the serial log.
func flashedAndRead(run, want string) ([]string, error) {
	files, err := record(run)
	if err != nil {
		return nil, err
	}
	var flashedAt int64 = -1
	read := false
	sc := bufio.NewScanner(bytes.NewReader(files["timeline.jsonl"]))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e struct {
			Seq  int64
			Type string
			Data struct {
				Operation string
				State     string
				Result    struct{ Bundle string }
			}
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch {
		case e.Type == "job_ended" && e.Data.Operation == "board.flash" && e.Data.State == "succeeded" && e.Data.Result.Bundle == want:
			flashedAt = e.Seq
		case e.Type == "operation" && flashedAt >= 0 && slices.Contains([]string{"serial.read", "serial.wait", "serial.follow"}, e.Data.Operation):
			read = true
		}
	}
	if flashedAt < 0 {
		return nil, errors.New("the flash of the bundle did not succeed")
	}
	if !read {
		return nil, errors.New("the serial log was not read after the flash")
	}
	var codes []string
	for name, content := range files {
		if strings.HasPrefix(name, "serial-") {
			for _, m := range keeper.FindAllSubmatch(content, -1) {
				codes = append(codes, string(m[1]))
			}
		}
	}
	if len(codes) == 0 {
		return nil, errors.New("the board printed no keeper code: the app did not boot")
	}
	return codes, nil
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
