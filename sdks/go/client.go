package guardrail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/alibaba/open-guardrail/sdks/go/openapi"
)

const (
	csrfHeaderName        = "X-Guardrail-CSRF"
	csrfHeaderValue       = "1"
	idempotencyHeaderName = "Idempotency-Key"
	traceIDHeaderName     = "X-Trace-ID"

	defaultTimeout                = 30 * time.Second
	defaultMaxRetries             = 0
	defaultRetryBaseDelay         = 100 * time.Millisecond
	defaultMaxResponseBytes int64 = 4 << 20
)

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient copies a custom http.Client, sharing its connection pool.
// Redirects are disabled so credentials stay on the configured origin.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			copied := *hc
			c.httpClient = &copied
		}
	}
}

// WithTimeout overrides the copied HTTP client's timeout in either option order.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithWorkspace scopes /api/v1alpha1 and /runtime/v1alpha1 requests to /workspaces/{workspaceId}.
func WithWorkspace(workspaceID string) Option {
	return func(c *Client) {
		c.workspaceID = strings.TrimSpace(workspaceID)
	}
}

// WithProject appends the projectId query parameter to workspace-scoped requests.
func WithProject(projectID string) Option {
	return func(c *Client) {
		c.projectID = strings.TrimSpace(projectID)
	}
}

// WithHeader adds a default header sent with every request (for example trusted-operator headers).
func WithHeader(key, value string) Option {
	return func(c *Client) {
		if c.headers == nil {
			c.headers = make(http.Header)
		}
		c.headers.Set(key, value)
	}
}

// WithBearerToken sets a default Authorization: Bearer <token> header for requests
// that do not specify a per-call SubmissionCredential.
func WithBearerToken(token string) Option {
	return func(c *Client) {
		if trimmed := strings.TrimSpace(token); trimmed != "" {
			if c.headers == nil {
				c.headers = make(http.Header)
			}
			c.headers.Set("Authorization", "Bearer "+trimmed)
		}
	}
}

// WithUserAgent sets a custom User-Agent header sent with every request.
func WithUserAgent(ua string) Option {
	return func(c *Client) {
		if trimmed := strings.TrimSpace(ua); trimmed != "" {
			if c.headers == nil {
				c.headers = make(http.Header)
			}
			c.headers.Set("User-Agent", trimmed)
		}
	}
}

// WithMaxRetries opts into retries for transport failures and HTTP 429/502/503/504
// on safe/idempotent requests. Retries are disabled by default.
func WithMaxRetries(n int) Option {
	return func(c *Client) {
		if n < 0 {
			n = 0
		}
		c.maxRetries = n
	}
}

// WithRetryBaseDelay sets the initial backoff delay between retries.
func WithRetryBaseDelay(d time.Duration) Option {
	return func(c *Client) {
		if d > 0 {
			c.retryBaseDelay = d
		}
	}
}

// Client is a thin, idiomatic Go client for the OpenGuardrail v1alpha1 HTTP API.
// It is safe for concurrent use by multiple goroutines once constructed.
type Client struct {
	baseURL          string
	workspaceID      string
	projectID        string
	headers          http.Header
	httpClient       *http.Client
	timeout          time.Duration
	maxRetries       int
	retryBaseDelay   time.Duration
	maxResponseBytes int64
	requestEditors   []RequestEditor
}

// RequestEditor adds caller authentication or tracing to each request. It may
// read verified actor information from ctx; it must not change the request URL,
// body, CSRF, idempotency key, or a Run's submission Authorization header.
// Set gateway credentials only when req.Header.Get("Authorization") == "";
// SubmitSnapshot already carries the Run bearer token.
type RequestEditor func(context.Context, *http.Request) error

// WithRequestEditor appends an authentication/tracing adapter. Editors also run
// on explicitly enabled retries, allowing short-lived signatures to be renewed.
func WithRequestEditor(editor RequestEditor) Option {
	return func(c *Client) {
		if editor != nil {
			c.requestEditors = append(c.requestEditors, editor)
		}
	}
}

// WithMaxResponseBytes bounds response bodies, including error responses.
func WithMaxResponseBytes(limit int64) Option {
	return func(c *Client) {
		if limit > 0 && limit < 1<<63-1 {
			c.maxResponseBytes = limit
		}
	}
}

// NewClient creates a new OpenGuardrail Client for baseURL (for example "http://127.0.0.1:8080").
func NewClient(baseURL string, opts ...Option) (*Client, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil, fmt.Errorf("open-guardrail: baseURL is required")
	}
	origin, err := url.Parse(trimmed)
	if err != nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") ||
		origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || origin.Opaque != "" {
		return nil, fmt.Errorf("open-guardrail: baseURL must be an HTTP(S) URL without credentials, query or fragment")
	}
	c := &Client{
		baseURL: trimmed,
		headers: make(http.Header),
		httpClient: &http.Client{
			Timeout: defaultTimeout,
		},
		maxRetries:       defaultMaxRetries,
		retryBaseDelay:   defaultRetryBaseDelay,
		maxResponseBytes: defaultMaxResponseBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.timeout > 0 {
		c.httpClient.Timeout = c.timeout
	}
	c.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c, nil
}

// WithScope returns a shallow copy of Client scoped to workspaceID and projectID
// while sharing the underlying http.Client connection pool.
func (c *Client) WithScope(workspaceID, projectID string) *Client {
	cp := *c
	cp.workspaceID = strings.TrimSpace(workspaceID)
	cp.projectID = strings.TrimSpace(projectID)
	cp.headers = c.headers.Clone()
	return &cp
}

// RequestOptions customizes per-request headers such as Idempotency-Key or If-None-Match.
type RequestOptions struct {
	// IdempotencyKey applies only to operations whose OpenAPI contract declares
	// Idempotency-Key. Other operations, such as PutBinding, ignore this field.
	// Supply a stable key when a write must survive process restarts or timeouts;
	// a generated key is reused within one call, not across separate calls.
	IdempotencyKey string
	IfNoneMatch    string
	Headers        map[string]string
}

// --- Meta, Health & Contract (6 operations) ---

func (c *Client) Liveness(ctx context.Context) (*openapi.Health, error) {
	var out openapi.Health
	if _, err := c.doJSON(ctx, http.MethodGet, "/livez", nil, nil, &out, requestMeta{unscoped: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Readiness(ctx context.Context) (*openapi.Health, error) {
	var out openapi.Health
	if _, err := c.doJSON(ctx, http.MethodGet, "/readyz", nil, nil, &out, requestMeta{unscoped: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Version(ctx context.Context) (*openapi.Version, error) {
	var out openapi.Version
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1alpha1/meta/version", nil, nil, &out, requestMeta{unscoped: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Capabilities(ctx context.Context) (*openapi.Capabilities, error) {
	var out openapi.Capabilities
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1alpha1/meta/capabilities", nil, nil, &out, requestMeta{unscoped: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetOpenAPI fetches the server's embedded OpenAPI YAML contract from /openapi.yaml.
func (c *Client) GetOpenAPI(ctx context.Context) (string, error) {
	_, body, err := c.doRaw(ctx, http.MethodGet, "/openapi.yaml", nil, nil, "application/yaml", requestMeta{unscoped: true})
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// WorkspaceSummary describes a registered workspace and its projects.
type WorkspaceSummary struct {
	WorkspaceID string           `json:"workspaceId"`
	DisplayName string           `json:"displayName"`
	Projects    []ProjectSummary `json:"projects"`
}

// ProjectSummary describes a project inside a workspace.
type ProjectSummary struct {
	ProjectID   string `json:"projectId"`
	DisplayName string `json:"displayName"`
}

func (c *Client) ListWorkspaces(ctx context.Context) ([]WorkspaceSummary, error) {
	var out []WorkspaceSummary
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1alpha1/workspaces", nil, nil, &out, requestMeta{unscoped: true}); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Scenes (6 operations) ---

func (c *Client) ListScenes(ctx context.Context) (openapi.SceneModelList, error) {
	var out openapi.SceneModelList
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1alpha1/scenes", nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) InitializeScene(ctx context.Context, key string, req openapi.InitializeSceneRequest, opts *RequestOptions) (*openapi.InitializedScene, error) {
	var out openapi.InitializedScene
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s:initialize", url.PathEscape(key))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, req, &out, requestMeta{csrf: true, idempotent: true, opts: opts}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetScene(ctx context.Context, key string) (*openapi.SceneModel, error) {
	var out openapi.SceneModel
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s", url.PathEscape(key))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateScene(ctx context.Context, key string, req openapi.SetSceneTTLRequest) (*openapi.SceneModel, error) {
	var out openapi.SceneModel
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s", url.PathEscape(key))
	if _, err := c.doJSON(ctx, http.MethodPatch, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteScene(ctx context.Context, key string) error {
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s", url.PathEscape(key))
	_, err := c.doJSON(ctx, http.MethodDelete, p, nil, nil, nil, requestMeta{csrf: true})
	return err
}

func (c *Client) SetDefaultPolicy(ctx context.Context, key string, req openapi.SetDefaultPolicyRequest) (*openapi.SceneModel, error) {
	var out openapi.SceneModel
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s/default-policy", url.PathEscape(key))
	if _, err := c.doJSON(ctx, http.MethodPut, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Policies & Revisions (15 operations) ---

func (c *Client) ListPolicies(ctx context.Context, sceneKey string) (openapi.PolicyList, error) {
	var out openapi.PolicyList
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s/policies", url.PathEscape(sceneKey))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreatePolicy(ctx context.Context, sceneKey string, req openapi.CreatePolicyRequest, opts *RequestOptions) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s/policies", url.PathEscape(sceneKey))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, req, &out, requestMeta{csrf: true, idempotent: true, opts: opts}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetPolicy(ctx context.Context, policyID string) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RenamePolicy(ctx context.Context, policyID, name string) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s", url.PathEscape(policyID))
	req := openapi.RenamePolicyRequest{Name: name}
	if _, err := c.doJSON(ctx, http.MethodPatch, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SetPolicySource(ctx context.Context, policyID string, req openapi.SetPolicySourceRequest) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/source", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPut, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SetPolicyMaintainers(ctx context.Context, policyID string, maintainers []string) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/maintainers", url.PathEscape(policyID))
	req := openapi.SetPolicyMaintainersRequest{Maintainers: maintainers}
	if _, err := c.doJSON(ctx, http.MethodPut, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SavePolicyDraft(ctx context.Context, policyID string, req openapi.PolicyDraftRequest) (*openapi.PolicyRevision, error) {
	var out openapi.PolicyRevision
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/draft", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPut, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetPolicyDraft(ctx context.Context, policyID string) (*openapi.PolicyRevision, error) {
	var out openapi.PolicyRevision
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/draft", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) PublishPolicyDraft(ctx context.Context, policyID string, req openapi.PolicyDraftRequest, opts *RequestOptions) (*openapi.PolicyRevision, error) {
	var out openapi.PolicyRevision
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/draft:publish", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, req, &out, requestMeta{csrf: true, idempotent: true, opts: opts}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListPolicyRevisions(ctx context.Context, policyID string, pageSize int, before int64) (*openapi.PolicyRevisionPage, error) {
	var out openapi.PolicyRevisionPage
	q := url.Values{}
	if pageSize > 0 {
		q.Set("pageSize", strconv.Itoa(pageSize))
	}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/revisions", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, q, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) PublishPolicyRevision(ctx context.Context, policyID string, req openapi.PublishPolicyRevisionRequest, opts *RequestOptions) (*openapi.PolicyRevision, error) {
	var out openapi.PolicyRevision
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/revisions", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, req, &out, requestMeta{csrf: true, idempotent: true, opts: opts}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ActivatePolicyRevision(ctx context.Context, policyID string, req openapi.ActivatePolicyRevisionRequest) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s/active-revision", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPut, p, nil, req, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ArchivePolicy(ctx context.Context, policyID string) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s:archive", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, nil, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UnarchivePolicy(ctx context.Context, policyID string) (*openapi.Policy, error) {
	var out openapi.Policy
	p := fmt.Sprintf("/api/v1alpha1/policies/%s:unarchive", url.PathEscape(policyID))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, nil, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetPolicyRevision(ctx context.Context, revisionID string) (*openapi.PolicyRevision, error) {
	var out openapi.PolicyRevision
	p := fmt.Sprintf("/api/v1alpha1/policy-revisions/%s", url.PathEscape(revisionID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Bindings (3 operations) ---

func (c *Client) ListBindings(ctx context.Context, sceneKey string, limit int, after string) (*openapi.BindingPage, error) {
	var out openapi.BindingPage
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if after != "" {
		q.Set("after", after)
	}
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s/bindings", url.PathEscape(sceneKey))
	if _, err := c.doJSON(ctx, http.MethodGet, p, q, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) PutBinding(ctx context.Context, sceneKey, kind, resourceID string, req openapi.PutBindingRequest, opts *RequestOptions) (*openapi.PolicyBinding, error) {
	var out openapi.PolicyBinding
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s/bindings/%s/%s", url.PathEscape(sceneKey), url.PathEscape(kind), url.PathEscape(resourceID))
	if _, err := c.doJSON(ctx, http.MethodPut, p, nil, req, &out, requestMeta{csrf: true, opts: opts}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteBinding(ctx context.Context, sceneKey, kind, resourceID string) error {
	p := fmt.Sprintf("/api/v1alpha1/scenes/%s/bindings/%s/%s", url.PathEscape(sceneKey), url.PathEscape(kind), url.PathEscape(resourceID))
	_, err := c.doJSON(ctx, http.MethodDelete, p, nil, nil, nil, requestMeta{csrf: true})
	return err
}

// --- Runtime Runs & Submissions (8 operations) ---

// ListRunsFilter specifies optional query filters for ListRuns and ListManagedRuns.
type ListRunsFilter struct {
	Status        string
	Result        string
	SceneKey      string
	CreatedBy     string
	BusinessID    string
	ReferenceKind string
	ReferenceID   string
	Limit         int
	Cursor        string
	IncludeTotal  bool
}

func (f *ListRunsFilter) toQuery() url.Values {
	q := url.Values{}
	if f == nil {
		return q
	}
	if f.Status != "" {
		q.Set("status", f.Status)
	}
	if f.Result != "" {
		q.Set("result", f.Result)
	}
	if f.SceneKey != "" {
		q.Set("sceneKey", f.SceneKey)
	}
	if f.CreatedBy != "" {
		q.Set("createdBy", f.CreatedBy)
	}
	if f.BusinessID != "" {
		q.Set("businessId", f.BusinessID)
	}
	if f.ReferenceKind != "" {
		q.Set("referenceKind", f.ReferenceKind)
	}
	if f.ReferenceID != "" {
		q.Set("referenceId", f.ReferenceID)
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.Cursor != "" {
		q.Set("cursor", f.Cursor)
	}
	if f.IncludeTotal {
		q.Set("includeTotal", "true")
	}
	return q
}

// CreateRunResult wraps the response of CreateRun, distinguishing between a fresh
// 201 Created (with SubmissionCredential) and a 200 OK idempotent replay.
type CreateRunResult struct {
	Run                  openapi.PolicyRun
	SubmissionCredential *openapi.RunSubmissionCredential
	Replayed             bool
}

func (c *Client) CreateRun(ctx context.Context, req openapi.CreatePolicyRunRequest, opts *RequestOptions) (*CreateRunResult, error) {
	var raw json.RawMessage
	status, err := c.doJSON(ctx, http.MethodPost, "/runtime/v1alpha1/runs", nil, req, &raw, requestMeta{csrf: true, idempotent: true, opts: opts})
	if err != nil {
		return nil, err
	}
	if status == http.StatusOK {
		var run openapi.PolicyRun
		if err := json.Unmarshal(raw, &run); err != nil {
			return nil, fmt.Errorf("open-guardrail: decode replayed PolicyRun: %w", err)
		}
		if run.Id == "" || run.SceneKey != req.SceneKey || !run.Status.Valid() {
			return nil, fmt.Errorf("open-guardrail: invalid replayed Run identity or status")
		}
		return &CreateRunResult{Run: run, Replayed: true}, nil
	}
	if status != http.StatusCreated {
		return nil, fmt.Errorf("open-guardrail: unexpected CreateRun HTTP status %d", status)
	}
	var created openapi.PolicyRunCreation
	if err := json.Unmarshal(raw, &created); err != nil {
		return nil, fmt.Errorf("open-guardrail: decode PolicyRunCreation: %w", err)
	}
	cred := created.SubmissionCredential
	if created.Run.Id == "" || created.Run.SceneKey != req.SceneKey || created.Run.Status != openapi.PolicyRunStatusOPEN ||
		cred.RunId != created.Run.Id || cred.Token == "" {
		return nil, fmt.Errorf("open-guardrail: invalid created Run or submission credential")
	}
	return &CreateRunResult{Run: created.Run, SubmissionCredential: &cred, Replayed: false}, nil
}

func (c *Client) ListRuns(ctx context.Context, filter *ListRunsFilter) (*openapi.PolicyRunPage, error) {
	var out openapi.PolicyRunPage
	if _, err := c.doJSON(ctx, http.MethodGet, "/runtime/v1alpha1/runs", filter.toQuery(), nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetRun(ctx context.Context, runID string) (*openapi.PolicyRun, error) {
	var out openapi.PolicyRun
	p := fmt.Sprintf("/runtime/v1alpha1/runs/%s", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	if out.Id != runID || !out.Status.Valid() {
		return nil, fmt.Errorf("open-guardrail: invalid Run identity or status")
	}
	return &out, nil
}

func (c *Client) RotateSubmissionCredential(ctx context.Context, runID string) (*openapi.RunSubmissionCredential, error) {
	var out openapi.RunSubmissionCredential
	p := fmt.Sprintf("/runtime/v1alpha1/runs/%s/submission-credential:rotate", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodPost, p, nil, nil, &out, requestMeta{csrf: true}); err != nil {
		return nil, err
	}
	if out.RunId != runID || out.Token == "" {
		return nil, fmt.Errorf("open-guardrail: invalid rotated submission credential")
	}
	return &out, nil
}

func (c *Client) SubmitSnapshot(ctx context.Context, runID, submissionToken string, req openapi.SnapshotSubmitRequest, opts *RequestOptions) (*openapi.SnapshotSubmission, error) {
	if strings.TrimSpace(submissionToken) == "" {
		return nil, fmt.Errorf("open-guardrail: submissionToken is required")
	}
	var out openapi.SnapshotSubmission
	p := fmt.Sprintf("/runtime/v1alpha1/runs/%s/submissions", url.PathEscape(runID))
	status, err := c.doJSON(ctx, http.MethodPost, p, nil, req, &out, requestMeta{
		idempotent:  true,
		bearerToken: submissionToken,
		opts:        opts,
	})
	if err != nil {
		return nil, err
	}
	if (status != http.StatusCreated && status != http.StatusOK) || out.Id == "" ||
		out.RunId != runID || out.BaseSubmissionNo != req.BaseSubmissionNo ||
		out.SubmissionNo != req.BaseSubmissionNo+1 || out.FinishRun != req.FinishRun || out.Verdict != req.Verdict {
		return nil, fmt.Errorf("open-guardrail: invalid Submission receipt")
	}
	return &out, nil
}

func (c *Client) GetRunPolicyRevision(ctx context.Context, runID string) (*openapi.PolicyRevision, error) {
	var out openapi.PolicyRevision
	p := fmt.Sprintf("/runtime/v1alpha1/runs/%s/policy-revision", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetRunSubmission(ctx context.Context, runID, submissionID string) (*openapi.StoredSubmission, error) {
	var out openapi.StoredSubmission
	p := fmt.Sprintf("/runtime/v1alpha1/runs/%s/submissions/%s", url.PathEscape(runID), url.PathEscape(submissionID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetRunReport(ctx context.Context, runID string) (*openapi.RunReport, error) {
	var out openapi.RunReport
	p := fmt.Sprintf("/runtime/v1alpha1/runs/%s/report", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Managed Runs & Audit (6 operations) ---

func (c *Client) ListManagedRuns(ctx context.Context, filter *ListRunsFilter) (*openapi.PolicyRunPage, error) {
	var out openapi.PolicyRunPage
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1alpha1/runs", filter.toQuery(), nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetManagedRun(ctx context.Context, runID string) (*openapi.PolicyRun, error) {
	var out openapi.PolicyRun
	p := fmt.Sprintf("/api/v1alpha1/runs/%s", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListManagedRunSubmissions(ctx context.Context, runID string, limit int, before int64) (*openapi.SubmissionPage, error) {
	var out openapi.SubmissionPage
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	p := fmt.Sprintf("/api/v1alpha1/runs/%s/submissions", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, q, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetManagedRunSubmission(ctx context.Context, runID, submissionID string) (*openapi.StoredSubmission, error) {
	var out openapi.StoredSubmission
	p := fmt.Sprintf("/api/v1alpha1/runs/%s/submissions/%s", url.PathEscape(runID), url.PathEscape(submissionID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetManagedRunReport(ctx context.Context, runID string) (*openapi.RunReport, error) {
	var out openapi.RunReport
	p := fmt.Sprintf("/api/v1alpha1/runs/%s/report", url.PathEscape(runID))
	if _, err := c.doJSON(ctx, http.MethodGet, p, nil, nil, &out, requestMeta{}); err != nil {
		return nil, err
	}
	return &out, nil
}

// AuditFilter specifies optional filters for ListAuditEvents.
type AuditFilter struct {
	EventType    string
	ActorID      string
	ResourceType string
	ResourceID   string
	Cursor       string
	From         int64
	To           int64
	Limit        int
	Redacted     *bool
}

func (c *Client) ListAuditEvents(ctx context.Context, filter *AuditFilter) (*openapi.AuditPage, error) {
	// The current server exposes audit reads only in the default scope.
	if (c.workspaceID != "" && c.workspaceID != "default") || (c.projectID != "" && c.projectID != "default") {
		return nil, fmt.Errorf("open-guardrail: audit reads support only the default workspace and project")
	}
	var out openapi.AuditPage
	q := url.Values{}
	if filter != nil {
		if filter.EventType != "" {
			q.Set("eventType", filter.EventType)
		}
		if filter.ActorID != "" {
			q.Set("actorId", filter.ActorID)
		}
		if filter.ResourceType != "" {
			q.Set("resourceType", filter.ResourceType)
		}
		if filter.ResourceID != "" {
			q.Set("resourceId", filter.ResourceID)
		}
		if filter.Cursor != "" {
			q.Set("cursor", filter.Cursor)
		}
		if filter.From > 0 {
			q.Set("from", strconv.FormatInt(filter.From, 10))
		}
		if filter.To > 0 {
			q.Set("to", strconv.FormatInt(filter.To, 10))
		}
		if filter.Limit > 0 {
			q.Set("limit", strconv.Itoa(filter.Limit))
		}
		if filter.Redacted != nil {
			q.Set("redacted", strconv.FormatBool(*filter.Redacted))
		}
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1alpha1/audit-events", q, nil, &out, requestMeta{unscoped: true}); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Internal transport ---

type requestMeta struct {
	unscoped    bool
	csrf        bool
	idempotent  bool
	retrySafe   bool // Can repeat without an Idempotency-Key.
	bearerToken string
	opts        *RequestOptions
}

func (c *Client) buildURL(path string, query url.Values, unscoped bool) string {
	resolved := path
	workspaceID := c.workspaceID
	if workspaceID == "" && c.projectID != "" {
		workspaceID = "default"
	}
	if !unscoped && workspaceID != "" {
		ws := url.PathEscape(workspaceID)
		if strings.HasPrefix(resolved, "/api/v1alpha1/") {
			resolved = "/api/v1alpha1/workspaces/" + ws + strings.TrimPrefix(resolved, "/api/v1alpha1")
		} else if strings.HasPrefix(resolved, "/runtime/v1alpha1/") {
			resolved = "/runtime/v1alpha1/workspaces/" + ws + strings.TrimPrefix(resolved, "/runtime/v1alpha1")
		}
	}
	q := url.Values{}
	for k, vals := range query {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	if !unscoped && c.projectID != "" && !q.Has("projectId") {
		q.Set("projectId", c.projectID)
	}
	u := c.baseURL + resolved
	if encoded := q.Encode(); encoded != "" {
		u += "?" + encoded
	}
	return u
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, body any, out any, meta requestMeta) (int, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("open-guardrail: marshal request body: %w", err)
		}
	}
	status, respBody, err := c.doRaw(ctx, method, path, query, encoded, "application/json", meta)
	if err != nil {
		return status, err
	}
	if out != nil {
		if len(bytes.TrimSpace(respBody)) == 0 || bytes.Equal(bytes.TrimSpace(respBody), []byte("null")) {
			return status, fmt.Errorf("open-guardrail: empty response for %s %s", method, path)
		}
		if rawOut, ok := out.(*json.RawMessage); ok {
			*rawOut = append((*rawOut)[:0], respBody...)
			return status, nil
		}
		if err := json.Unmarshal(respBody, out); err != nil {
			return status, fmt.Errorf("open-guardrail: decode response for %s %s: %w", method, path, err)
		}
	}
	return status, nil
}

func (c *Client) doRaw(ctx context.Context, method, path string, query url.Values, encodedBody []byte, accept string, meta requestMeta) (int, []byte, error) {
	targetURL := c.buildURL(path, query, meta.unscoped)
	if c.httpClient.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.httpClient.Timeout)
		defer cancel()
	}

	// Freeze the Idempotency-Key once so retries send the exact same key.
	idempotencyKey := ""
	if meta.idempotent {
		if meta.opts != nil {
			idempotencyKey = strings.TrimSpace(meta.opts.IdempotencyKey)
		}
		if idempotencyKey == "" {
			idempotencyKey = newIdempotencyKey()
		}
	}
	headers := c.headers.Clone()
	if meta.opts != nil {
		if meta.opts.IfNoneMatch != "" {
			headers.Set("If-None-Match", meta.opts.IfNoneMatch)
		}
		for key, value := range meta.opts.Headers {
			headers.Set(key, value)
		}
	}
	headers.Set("Accept", accept)
	if encodedBody != nil {
		headers.Set("Content-Type", "application/json")
	}
	// Protocol headers are authoritative, even when custom headers are provided.
	headers.Del(idempotencyHeaderName)
	if idempotencyKey != "" {
		headers.Set(idempotencyHeaderName, idempotencyKey)
	}
	if meta.csrf {
		headers.Set(csrfHeaderName, csrfHeaderValue)
	}
	if meta.bearerToken != "" {
		headers.Set("Authorization", "Bearer "+meta.bearerToken)
		headers.Del(csrfHeaderName)
	}

	canRetry := meta.retrySafe || isRetrySafe(method, idempotencyKey != "")
	maxAttempts := 1
	if canRetry && c.maxRetries > 0 {
		maxAttempts += c.maxRetries
	}

	for attempt := 0; attempt < maxAttempts; attempt++ {
		var bodyReader io.Reader
		if encodedBody != nil {
			bodyReader = bytes.NewReader(encodedBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
		if err != nil {
			return 0, nil, fmt.Errorf("open-guardrail: build request: %w", err)
		}
		req.Header = headers.Clone()
		for _, edit := range c.requestEditors {
			if err := edit(ctx, req); err != nil {
				return 0, nil, fmt.Errorf("open-guardrail: request editor: %w", err)
			}
		}
		if req.URL.String() != targetURL || req.Method != method ||
			req.Header.Get(idempotencyHeaderName) != idempotencyKey ||
			(meta.csrf && req.Header.Get(csrfHeaderName) != csrfHeaderValue) ||
			(meta.bearerToken != "" && req.Header.Get("Authorization") != "Bearer "+meta.bearerToken) {
			return 0, nil, fmt.Errorf("open-guardrail: request editor changed the target or protocol headers")
		}
		if req.Header.Get("Authorization") != "" && req.URL.Scheme != "https" {
			ip := net.ParseIP(req.URL.Hostname())
			if ip == nil || !ip.IsLoopback() {
				return 0, nil, fmt.Errorf("open-guardrail: credentials require HTTPS except for literal loopback addresses")
			}
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if attempt+1 < maxAttempts && ctx.Err() == nil {
				if waitErr := sleepWithContext(ctx, c.backoffDelay(attempt, "")); waitErr != nil {
					return 0, nil, &RequestError{Method: method, Path: path, IdempotencyKey: idempotencyKey, OutcomeUnknown: method != http.MethodGet && method != http.MethodHead, Err: waitErr}
				}
				continue
			}
			return 0, nil, &RequestError{Method: method, Path: path, IdempotencyKey: idempotencyKey, OutcomeUnknown: method != http.MethodGet && method != http.MethodHead, Err: err}
		}

		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
		_ = resp.Body.Close()
		if readErr != nil || int64(len(respBody)) > c.maxResponseBytes {
			if readErr == nil {
				readErr = fmt.Errorf("response exceeds %d bytes", c.maxResponseBytes)
			}
			return resp.StatusCode, nil, &RequestError{Method: method, Path: path, IdempotencyKey: idempotencyKey, OutcomeUnknown: method != http.MethodGet && method != http.MethodHead, Err: readErr}
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.StatusCode, respBody, nil
		}

		if attempt+1 < maxAttempts && isRetryableStatus(resp.StatusCode) {
			delay := c.backoffDelay(attempt, resp.Header.Get("Retry-After"))
			if waitErr := sleepWithContext(ctx, delay); waitErr != nil {
				return resp.StatusCode, nil, &RequestError{Method: method, Path: path, IdempotencyKey: idempotencyKey, OutcomeUnknown: method != http.MethodGet && method != http.MethodHead, Err: waitErr}
			}
			continue
		}

		apiErr := parseAPIError(resp.StatusCode, resp.Header.Get(traceIDHeaderName), respBody)
		apiErr.IdempotencyKey = idempotencyKey
		return resp.StatusCode, nil, apiErr
	}
	return 0, nil, fmt.Errorf("open-guardrail: %s %s: exhausted retries", method, path)
}

func parseAPIError(statusCode int, traceID string, respBody []byte) *APIError {
	apiErr := &APIError{
		StatusCode: statusCode,
		TraceID:    traceID,
	}
	var errPayload openapi.Error
	if err := json.Unmarshal(respBody, &errPayload); err == nil && (errPayload.Code != "" || errPayload.Message != "") {
		apiErr.Code = errPayload.Code
		apiErr.Message = errPayload.Message
		if errPayload.TraceId != "" {
			apiErr.TraceID = errPayload.TraceId
		}
		return apiErr
	}
	// Proxies may return HTML or sensitive diagnostics; do not expose raw bodies.
	apiErr.Message = http.StatusText(statusCode)
	return apiErr
}

func isRetrySafe(method string, hasIdempotencyKey bool) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	case http.MethodPost:
		return hasIdempotencyKey
	default:
		return false
	}
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func (c *Client) backoffDelay(attempt int, retryAfter string) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		if int64(secs) > int64((1<<63-1)/time.Second) {
			return time.Duration(1<<63 - 1)
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(retryAfter); err == nil && time.Until(when) > 0 {
		return time.Until(when)
	}
	base := c.retryBaseDelay
	if base <= 0 {
		base = defaultRetryBaseDelay
	}
	for i := 0; i < attempt; i++ {
		if base >= 15*time.Second {
			return 30 * time.Second
		}
		base *= 2
	}
	return base
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func newIdempotencyKey() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("og-%d", time.Now().UnixNano())
	}
	return "og-" + hex.EncodeToString(buf[:])
}
