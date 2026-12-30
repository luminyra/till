// Package admin calls till's operator API with a per-request Ward user token.
package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	origin string
	http   *http.Client
}

// New accepts an HTTPS origin or loopback HTTP. Redirects are disabled.
func New(origin string) (*Client, error) {
	return NewWithClient(origin, &http.Client{Timeout: 25 * time.Second})
}

// NewWithClient copies h. Use a trusted transport without automatic write retries.
func NewWithClient(origin string, h *http.Client) (*Client, error) {
	u, err := url.Parse(origin)
	if h == nil || err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(origin, "?#") || (u.Path != "" && u.Path != "/") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return nil, errors.New("till admin: invalid origin or HTTP client")
	}
	copy := *h
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	copy.Jar = nil
	return &Client{origin: u.Scheme + "://" + u.Host, http: &copy}, nil
}

// Error retains the HTTP status and the server's error fields.
type Error struct {
	Status    int    `json:"-"`
	RequestID string `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Field     string `json:"field"`
}

func (e *Error) Error() string { return fmt.Sprintf("till admin: HTTP %d", e.Status) }

// Check only the compact JWT form to catch misplaced service keys.
// The operator API verifies the signature, audience and roles.
var credential = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

func segment(s string) string {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\\x00") {
		return ""
	}
	return url.PathEscape(s)
}

func call[T any](ctx context.Context, c *Client, token, method, path string, q url.Values, body any) (T, error) {
	var zero T
	if !credential.MatchString(token) || strings.Contains(path, "//") || strings.HasSuffix(path, "/") {
		return zero, errors.New("till admin: invalid token or path parameter")
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return zero, err
		}
		reader = bytes.NewReader(data)
	}
	endpoint := c.origin + "/v1/" + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return zero, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		problem := &Error{Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-Id")}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(problem)
		return zero, problem
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return zero, err
	}
	if len(data) > limit {
		return zero, errors.New("till admin: response too large")
	}
	var out *T
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // Preserve integer amounts in unstructured audit details.
	if err := dec.Decode(&out); err != nil {
		return zero, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return zero, errors.New("till admin: unexpected trailing data")
	}
	if out == nil {
		return zero, errors.New("till admin: empty response")
	}
	return *out, nil
}
