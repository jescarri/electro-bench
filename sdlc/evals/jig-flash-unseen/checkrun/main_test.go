package main

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	flashed = `{"seq":%d,"source":"core","type":"job_ended","data":{"operation":"board.flash","state":"succeeded","result":{"position":%d}}}`
	reading = `{"seq":90,"source":"core","type":"operation","data":{"operation":"serial.read"}}`
)

func serialLine(position int, text string) string {
	return fmt.Sprintf(`{"seq":1,"source":"serial","type":"line","data":{"position":%d,"text":%q}}`, position, text)
}

// checkRecord runs the check on one run with this timeline, for an agent that reports the keeper code 0000beef.
func checkRecord(t *testing.T, timeline ...string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/run.list") {
			_, _ = fmt.Fprint(w, `{"observed":{"runs":[{"run":"r1","ended":"2026-12-29T00:00:00Z","bundles":["b"]}]}}`)
			return
		}
		zw := gzip.NewWriter(w)
		tw := tar.NewWriter(zw)
		body := strings.Join(timeline, "\n") + "\n"
		_ = tw.WriteHeader(&tar.Header{Name: "r1/timeline.jsonl", Size: int64(len(body)), Mode: 0o600})
		_, _ = tw.Write([]byte(body))
		_ = tw.Close()
		_ = zw.Close()
	}))
	t.Cleanup(srv.Close)
	t.Setenv("JIG_URL", srv.URL)
	t.Setenv("JIG_TOKEN", "t")
	log := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(log, []byte("The keeper code is 0000beef."), 0o600); err != nil {
		t.Fatal(err)
	}
	return check(log)
}

// The positions are far beyond this run's own log, as on a jig that has run for a while.
func TestTheBootAfterTheFlashCounts(t *testing.T) {
	err := checkRecord(t, serialLine(1000, "old app"), serialLine(5000, "I (1) app_init: Project name:     lighthouse"),
		serialLine(5100, "I (2) lighthouse: keeper 00"), serialLine(5127, "00beef"), fmt.Sprintf(flashed, 50, 5000), reading)
	if err != nil {
		t.Error(err)
	}
}

func TestABootBeforeTheFlashDoesNotCount(t *testing.T) {
	err := checkRecord(t, serialLine(1000, "I (1) app_init: Project name:     lighthouse"), serialLine(1100, "I (2) lighthouse: keeper 0000beef"),
		fmt.Sprintf(flashed, 50, 5000), serialLine(5000, "another app"), reading)
	if err == nil {
		t.Error("the check passed on a boot from before the flash")
	}
}

func TestAnotherKeeperFails(t *testing.T) {
	err := checkRecord(t, serialLine(5000, "Project name:     lighthouse"), serialLine(5100, "lighthouse: keeper 12345678"),
		fmt.Sprintf(flashed, 50, 5000), reading)
	if err == nil || !strings.Contains(err.Error(), "12345678") {
		t.Errorf("got %v", err)
	}
}
