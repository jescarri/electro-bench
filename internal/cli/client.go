package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

type client struct {
	base, token string
	run         string // run ID, when this client holds the jig
}

// operation is an entry of the jig's operation list.
type operation struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Input       *jsonschema.Schema `json:"input"`
	Job         bool               `json:"job"`
	Stream      bool               `json:"stream"`
}

// answer is the part of a result the CLI itself looks at.
type answer struct {
	OK        *bool           `json:"ok"`
	Heartbeat bool            `json:"heartbeat"`
	Status    int             `json:"status"` // of an error in a stream that had started
	Observed  json.RawMessage `json:"observed"`
	Error     struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
	} `json:"error"`
}

// No total time limit: a stream or a wait may last long. A dead jig is noticed when connecting.
var httpClient = &http.Client{Transport: &http.Transport{
	Proxy:               http.ProxyFromEnvironment,
	DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
	TLSHandshakeTimeout: 10 * time.Second,
	// An upload waits this long for the jig to refuse it before it sends the body.
	ExpectContinueTimeout: 2 * time.Second,
}}

func unreachable(format string, args ...any) *failure {
	return &failure{exit: ExitUnreachable, code: "jig_unreachable", reason: fmt.Sprintf(format, args...)}
}

// errInterrupted is returned when this program was told to stop while it waited.
func errInterrupted() *failure {
	return &failure{exit: ExitInterrupted, code: "interrupted", reason: "stopped before the jig had answered"}
}

func (c *client) send(ctx context.Context, method, path string, body io.Reader, length int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, usagef("%v", err)
	}
	if length > 0 {
		req.ContentLength = length
	}
	if method == http.MethodPut {
		req.Header.Set("Expect", "100-continue")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if c.run != "" {
		req.Header.Set("Jig-Run", c.run)
	}
	resp, err := httpClient.Do(req)
	if ctx.Err() != nil {
		if err == nil {
			_ = resp.Body.Close()
		}
		return nil, errInterrupted()
	}
	if err != nil {
		return nil, unreachable("%v", err)
	}
	return resp, nil
}

// read passes every answer line to print and turns a failed one into an exit code.
func read(resp *http.Response, print func([]byte)) error {
	defer func() { _ = resp.Body.Close() }()
	r := bufio.NewReaderSize(resp.Body, 64<<10)
	lines := 0
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var a answer
			if json.Unmarshal(line, &a) != nil || (a.OK == nil && !a.Heartbeat) {
				return unreachable("%s answered with HTTP status %d, but not as a jig", resp.Request.URL.Host, resp.StatusCode)
			}
			lines++
			if !a.Heartbeat {
				print(line)
				if !*a.OK {
					status := resp.StatusCode
					if a.Status != 0 {
						status = a.Status
					}
					return &failure{exit: exitCode(status), code: a.Error.Code, reason: a.Error.Reason, printed: true}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			if lines == 0 && resp.StatusCode != http.StatusOK {
				return unreachable("%s answered with HTTP status %d, but not as a jig", resp.Request.URL.Host, resp.StatusCode)
			}
			return nil
		}
		if err != nil && resp.Request.Context().Err() != nil {
			return errInterrupted()
		}
		if err != nil {
			return unreachable("the connection broke: %v", err)
		}
	}
}

func exitCode(status int) int {
	switch status {
	case http.StatusUnauthorized, http.StatusConflict:
		return ExitRefused
	case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge:
		return ExitUsage
	default:
		return ExitJigError
	}
}

func (c *client) get(ctx context.Context, path string, print func([]byte)) error {
	resp, err := c.send(ctx, http.MethodGet, path, nil, 0)
	if err != nil {
		return err
	}
	return read(resp, print)
}

func (c *client) call(ctx context.Context, op string, input map[string]any, print func([]byte)) error {
	b, err := json.Marshal(input)
	if err != nil {
		return usagef("%v", err)
	}
	resp, err := c.send(ctx, http.MethodPost, "/v1/ops/"+op, bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return err
	}
	return read(resp, print)
}

func (c *client) operations(ctx context.Context) (map[string]*operation, error) {
	var list struct {
		Operations []*operation `json:"operations"`
	}
	err := c.get(ctx, "/v1/ops", func(line []byte) {
		var a answer
		if json.Unmarshal(line, &a) == nil {
			_ = json.Unmarshal(a.Observed, &list)
		}
	})
	var f *failure
	if errors.As(err, &f) {
		f.printed = false // the answer was read here, not shown
	}
	if err != nil {
		return nil, err
	}
	ops := make(map[string]*operation, len(list.Operations))
	for _, o := range list.Operations {
		ops[o.Name] = o
	}
	return ops, nil
}
