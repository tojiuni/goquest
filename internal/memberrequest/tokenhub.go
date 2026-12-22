package memberrequest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrDisabled is returned when the tokenhub integration is not configured.
var ErrDisabled = errors.New("member request: tokenhub integration disabled")

// Approval is the tokenhub view of one member approval.
type Approval struct {
	Status          string    `json:"status"`
	ApprovedBy      string    `json:"approved_by"`
	ApprovedByEmail string    `json:"approved_by_email"`
	DecidedAt       time.Time `json:"decided_at"`
	Digest          string    `json:"digest"`
}

// ApprovalClient is the part of tokenhub goquest uses.
type ApprovalClient interface {
	Create(ctx context.Context, requestKey string, reason []byte) (string, error)
	Get(ctx context.Context, approvalID string) (*Approval, error)
}

// Config comes from the environment. Any empty field disables the feature.
type Config struct {
	TokenhubURL  string // base URL, e.g. http://tokenhub.ai-assistant.svc.cluster.local:8300
	TokenURL     string // OAuth2 token endpoint for the goquest service actor
	ClientID     string
	ClientSecret string
}

func (c Config) Enabled() bool {
	return c.TokenhubURL != "" && c.TokenURL != "" && c.ClientID != "" && c.ClientSecret != ""
}

// tokenSource fetches a client_credentials token and caches it until shortly
// before expiry. Credentials go in the Authorization header, never in argv.
type tokenSource struct {
	cfg    Config
	client *http.Client
	mu     sync.Mutex
	token  string
	expiry time.Time
	now    func() time.Time
}

func (ts *tokenSource) get(ctx context.Context) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.token != "" && ts.now().Before(ts.expiry.Add(-60*time.Second)) {
		return ts.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"tokenhub:member-approval"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(ts.cfg.ClientID, ts.cfg.ClientSecret)
	resp, err := ts.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token request: status %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return "", fmt.Errorf("token response: %w", err)
	}
	if out.AccessToken == "" || out.ExpiresIn <= 0 {
		return "", errors.New("token response: missing token or expiry")
	}
	ts.token = out.AccessToken
	ts.expiry = ts.now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return ts.token, nil
}

// HTTPApprovalClient calls tokenhub's internal member-approval endpoints.
type HTTPApprovalClient struct {
	base   string
	client *http.Client
	tokens *tokenSource
}

func NewHTTPApprovalClient(cfg Config) *HTTPApprovalClient {
	hc := &http.Client{Timeout: 10 * time.Second}
	return &HTTPApprovalClient{
		base:   strings.TrimRight(cfg.TokenhubURL, "/"),
		client: hc,
		tokens: &tokenSource{cfg: cfg, client: hc, now: time.Now},
	}
}

func (c *HTTPApprovalClient) do(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	tok, err := c.tokens.get(ctx)
	if err != nil {
		return nil, 0, err
	}
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("tokenhub %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<18))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

func (c *HTTPApprovalClient) Create(ctx context.Context, requestKey string, reason []byte) (string, error) {
	body, err := json.Marshal(map[string]any{
		"request_key": requestKey,
		"reason":      json.RawMessage(reason),
	})
	if err != nil {
		return "", err
	}
	data, status, err := c.do(ctx, http.MethodPost, "/internal/v1/member-approvals", body)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return "", fmt.Errorf("tokenhub create approval: status %d", status)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.ID == "" {
		return "", errors.New("tokenhub create approval: missing id")
	}
	return out.ID, nil
}

func (c *HTTPApprovalClient) Get(ctx context.Context, approvalID string) (*Approval, error) {
	data, status, err := c.do(ctx, http.MethodGet, "/internal/v1/member-approvals/"+url.PathEscape(approvalID), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("tokenhub get approval: status %d", status)
	}
	var a Approval
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("tokenhub get approval: %w", err)
	}
	return &a, nil
}
