package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

var retryBudget = 2 * time.Minute

const maxRetryAfter = 60 * time.Second

var errNoToken = errors.New("kiroku: no API token; set the provider's token or KIROKU_TOKEN")

var errNotConfigured = errors.New("the kiroku provider is not configured: its url or token is unknown until apply")

type Client struct {
	baseURL   string
	token     string
	userAgent string
	http      *http.Client
}

func New(baseURL, token, userAgent string, hc *http.Client) *Client {
	refusingRedirects := http.Client{Timeout: 30 * time.Second}
	if hc != nil {
		refusingRedirects = *hc
	}
	// A followed redirect turns POST into GET and drops the token: a wrong url must fail, not half-work.
	refusingRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), token: token, userAgent: userAgent, http: &refusingRedirects}
}

type APIError struct {
	Status  int
	Code    string
	Message string
	Method  string
	Path    string
	Fields  map[string]string
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: %d %s", e.Method, e.Path, e.Status, e.Message)
	for _, field := range slices.Sorted(maps.Keys(e.Fields)) {
		fmt.Fprintf(&b, "\n%s: %s", field, e.Fields[field])
	}
	return b.String()
}

// IsNotFound trusts only kiroku's own 404: a proxy's 404 for a wrong url must not drop state.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound && apiErr.Code == "not_found"
}

func IsConflict(err error) bool { return hasStatus(err, http.StatusConflict) }

func IsArchived(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && apiErr.Message == "the project is archived"
}

func hasStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == status
}

// Do retries kiroku's own 429 and 503 for every method: kiroku refuses those before doing any work.
// A proxy's 429 or 503 promises nothing about a POST, so it is not retried.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	if c == nil {
		return errNotConfigured
	}
	if c.token == "" {
		return errNoToken
	}
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(retryBudget)
	backoff := time.Second
	for {
		reply, apiErr, retryAfter, err := c.send(ctx, method, path, body)
		if err != nil {
			return err
		}
		if apiErr == nil {
			if out == nil || len(reply) == 0 {
				return nil
			}
			return json.Unmarshal(reply, out)
		}
		if !retryable(apiErr) {
			return apiErr
		}
		wait := retryWait(apiErr.Status, retryAfter, backoff)
		if apiErr.Status == http.StatusServiceUnavailable {
			backoff *= 2
		}
		if time.Now().Add(wait).After(deadline) {
			return apiErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func retryable(apiErr *APIError) bool {
	switch apiErr.Status {
	case http.StatusTooManyRequests:
		return apiErr.Code == "rate_limited"
	case http.StatusServiceUnavailable:
		return apiErr.Code == "starting" || apiErr.Code == "unavailable"
	}
	return false
}

// retryWait honours Retry-After on a 429 and never waits less than it on a 503, which backs off too.
func retryWait(status int, retryAfter, backoff time.Duration) time.Duration {
	wait := retryAfter
	if status == http.StatusServiceUnavailable || wait <= 0 {
		wait = max(retryAfter, backoff)
	}
	return min(wait, maxRetryAfter)
}

func (c *Client) send(ctx context.Context, method, path string, body []byte) ([]byte, *APIError, time.Duration, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, 0, err
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, 0, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return reply, nil, 0, nil
	}
	apiErr := &APIError{Status: resp.StatusCode, Method: method, Path: path, Message: http.StatusText(resp.StatusCode)}
	if resp.StatusCode < 400 {
		apiErr.Message = fmt.Sprintf("kiroku answered %d %s; check the provider url", resp.StatusCode, resp.Header.Get("Location"))
		return nil, apiErr, 0, nil
	}
	var envelope struct {
		Error struct {
			Code    string            `json:"code"`
			Message string            `json:"message"`
			Fields  map[string]string `json:"fields"`
		} `json:"error"`
	}
	if json.Unmarshal(reply, &envelope) == nil && envelope.Error.Message != "" {
		apiErr.Code, apiErr.Message, apiErr.Fields = envelope.Error.Code, envelope.Error.Message, envelope.Error.Fields
	} else if resp.StatusCode == http.StatusNotFound {
		apiErr.Message = "kiroku did not answer this 404 (no kiroku error body); check the provider url"
	}
	seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return nil, apiErr, time.Duration(seconds) * time.Second, nil
}
