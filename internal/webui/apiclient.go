package webui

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
	"time"
)

// apiTimeout bounds each call from the web UI to the REST API.
const apiTimeout = 5 * time.Second

// maxAPIResponse bounds an API response body read by the web UI (a raw
// page can be several MB of JSON).
const maxAPIResponse = 32 << 20

// apiClient calls the REST API server-side (D-18). The credentials of the
// logged-in user are sent as HTTP Basic to the configured API origin only:
// redirects are never followed, and every URL is built from the fixed base
// URL plus a path chosen by the web UI, never from user input or API data.
type apiClient struct {
	base   *url.URL
	client *http.Client
}

// credentials are one user's API credentials.
type credentials struct {
	User, Password string
}

// apiError is an API answer other than 2xx.
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("API answered %d %s: %s", e.Status, e.Code, e.Message)
}

// errAPIUnavailable means the API could not be reached or answered
// something that is not the API's JSON.
var errAPIUnavailable = errors.New("the REST API is not reachable")

// newAPIClient checks the base URL and returns a client that never follows
// redirects (a redirect would carry the Authorization header elsewhere).
func newAPIClient(baseURL string, client *http.Client) (*apiClient, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("API base URL %q must be an http(s) origin with an optional path, without credentials or query", baseURL)
	}
	if client == nil {
		client = &http.Client{}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &apiClient{base: u, client: &c}, nil
}

// get calls GET path?query and decodes a 2xx JSON answer into out.
func (c *apiClient) get(ctx context.Context, cred *credentials, path string, query url.Values, out any) error {
	return c.do(ctx, cred, http.MethodGet, path, query, nil, out)
}

// post calls POST path with a JSON body.
func (c *apiClient) post(ctx context.Context, cred *credentials, path string, body, out any) error {
	return c.do(ctx, cred, http.MethodPost, path, nil, body, out)
}

func (c *apiClient) do(ctx context.Context, cred *credentials, method, path string, query url.Values, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	u := *c.base
	u.Path = c.base.Path + path
	u.RawQuery = query.Encode()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding the request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cred != nil {
		req.SetBasicAuth(cred.User, cred.Password)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		// The error names the URL, never the credentials (they are in a header).
		return fmt.Errorf("%w: %v", errAPIUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse+1))
	if err != nil {
		return fmt.Errorf("%w: reading the answer: %v", errAPIUnavailable, err)
	}
	if len(data) > maxAPIResponse {
		return fmt.Errorf("%w: the answer is larger than %d bytes", errAPIUnavailable, maxAPIResponse)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if json.Unmarshal(data, &e) != nil || e.Error.Code == "" {
			return fmt.Errorf("%w: HTTP %d without an API error body", errAPIUnavailable, resp.StatusCode)
		}
		return &apiError{Status: resp.StatusCode, Code: e.Error.Code, Message: e.Error.Message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: invalid JSON: %v", errAPIUnavailable, err)
	}
	return nil
}

// health calls the public GET /health. It decodes the body for 200 and 503
// (degraded) alike.
func (c *apiClient) health(ctx context.Context) (healthData, error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	u := *c.base
	u.Path = c.base.Path + "/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return healthData{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return healthData{}, fmt.Errorf("%w: %v", errAPIUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var h healthData
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
		return healthData{}, fmt.Errorf("%w: health answered HTTP %d", errAPIUnavailable, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h); err != nil || h.API == "" {
		return healthData{}, fmt.Errorf("%w: unreadable health answer", errAPIUnavailable)
	}
	return h, nil
}

// isAPIError reports whether err is an API answer with this status and,
// if code is not empty, this error code.
func isAPIError(err error, status int, code string) bool {
	var e *apiError
	return errors.As(err, &e) && e.Status == status && (code == "" || e.Code == code)
}
