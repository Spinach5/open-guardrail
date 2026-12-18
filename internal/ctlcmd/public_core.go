package ctlcmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// runPublicCore supplies public transport and output to the same command tree
// used by the internal CLI. The surrounding public parser retains diagnostics,
// workspace discovery, audit and plugin dispatch.
func runPublicCore(args []string, server, workspace, project, _ string, _ bool, out io.Writer) error {
	if server == "" {
		server = defaultServerURL()
	}
	origin, err := parseServer(server)
	if err != nil {
		return usageError(err.Error())
	}
	if origin.Path != "" {
		return usageError("server must be an origin without a path")
	}
	transport := &publicCoreTransport{server: server, workspace: workspace, project: project, token: os.Getenv("OPEN_GUARDRAIL_TOKEN"), client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	root := NewRootCmd(RootOptions{
		Name:    "guardrailctl",
		Request: transport.request,
		Emit: func(raw json.RawMessage) error {
			if len(raw) == 0 {
				return nil
			}
			_, err := fmt.Fprintln(out, string(raw))
			return err
		},
		ReadFile: func(path string, limit int64) ([]byte, error) {
			data, err := readInputFile(path, limit)
			if err != nil {
				return nil, usageError("input must be a readable regular file within the size limit")
			}
			return data, nil
		},
		Usage:                   usageError,
		Rejected:                func(message string) error { return &commandError{kind: exitServerRejected, message: message} },
		InternalError:           internalError,
		Server:                  func() string { return server },
		Stdout:                  out,
		SetOperationID:          func(value string) { transport.operationID = value },
		IncludeReportExport:     true,
		IncludeCredentialRotate: true,
		IsRetryable: func(err error) bool {
			return commandExitCode(err) == exitConnection || strings.Contains(err.Error(), "HTTP 429")
		},
		WaitRetryAfter: func() time.Duration { return transport.retryAfter },
	})
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		var commandErr *commandError
		if errors.As(err, &commandErr) {
			return err
		}
		return usageError(err.Error())
	}
	return nil
}

type publicCoreTransport struct {
	server, workspace, project, token, operationID string
	compatible                                     bool
	client                                         *http.Client
	retryAfter                                     time.Duration
}

// CoreResponseLimit matches the original command path before workspace routing.
// Only endpoints that echo a Spec need the larger response budget.
func CoreResponseLimit(method, endpoint string) int64 {
	for _, pattern := range []string{
		"POST /api/v1alpha1/scenes/*:initialize",
		"GET /api/v1alpha1/policies/*/draft",
		"PUT /api/v1alpha1/policies/*/draft",
		"POST /api/v1alpha1/policies/*/draft:publish",
		"POST /api/v1alpha1/policies/*/revisions",
		"GET /api/v1alpha1/policy-revisions/*",
		"GET /runtime/v1alpha1/runs/*/policy-revision",
	} {
		if ok, _ := path.Match(pattern, method+" "+endpoint); ok {
			return SpecResponseLimit
		}
	}
	return 2 << 20
}

func (c *publicCoreTransport) request(ctx context.Context, method, path string, body any, scope bool, submissionToken string) (json.RawMessage, error) {
	c.retryAfter = 0
	limit := CoreResponseLimit(method, path)
	if !c.compatible && scope {
		client, err := newAPIClient(c.server, "", 15*time.Second, diagnosticResponseLimit, true)
		if err != nil {
			return nil, err
		}
		if err := client.ensureCompatible(ctx); err != nil {
			return nil, err
		}
		c.compatible = true
	}
	if scope && c.workspace != "" {
		for _, prefix := range []string{"/api/v1alpha1", "/runtime/v1alpha1"} {
			if strings.HasPrefix(path, prefix+"/") {
				path = prefix + "/workspaces/" + url.PathEscape(c.workspace) + strings.TrimPrefix(path, prefix)
				break
			}
		}
	}
	origin, err := url.Parse(c.server + path)
	if err != nil {
		return nil, usageError("invalid request path")
	}
	if scope && c.project != "" {
		query := origin.Query()
		query.Set("projectId", c.project)
		origin.RawQuery = query.Encode()
	}
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, usageError("invalid request body")
		}
		input = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, origin.String(), input)
	if err != nil {
		return nil, usageError("invalid request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("X-Guardrail-CSRF", "1")
	}
	if method == http.MethodPost {
		key := c.operationID
		if key == "" {
			var random [16]byte
			if _, err := rand.Read(random[:]); err != nil {
				return nil, internalError("cannot generate operation ID")
			}
			key = hex.EncodeToString(random[:])
		}
		req.Header.Set("Idempotency-Key", key)
	}
	token := c.token
	if submissionToken != "" {
		token = submissionToken
	}
	if token != "" {
		if _, err := newAPIClient(c.server, token, 15*time.Second, limit, true); err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if c.client == nil {
		c.client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, transportError(err, method != http.MethodGet)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		if seconds, parseErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); parseErr == nil && seconds > 0 {
			c.retryAfter = time.Duration(seconds) * time.Second
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, transportError(err, method != http.MethodGet)
	}
	if int64(len(data)) > limit {
		return nil, internalError("response exceeds size limit")
	}
	if err := validateResponse(rawHTTPResponse{body: data, status: resp.StatusCode}, limit, "request", method != http.MethodGet); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return json.RawMessage(`null`), nil
	}
	if !json.Valid(data) {
		return nil, internalError("invalid JSON response")
	}
	return data, nil
}

type rawHTTPResponse struct {
	body   []byte
	status int
}

func (r rawHTTPResponse) GetBody() []byte { return r.body }
func (r rawHTTPResponse) StatusCode() int { return r.status }
