package peer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/status"
)

const maxResponseBytes = 1 << 20

type Client struct {
	urls    map[string]string
	secret  string
	timeout time.Duration
	http    *http.Client
}

type Error struct {
	Role    string
	Status  int
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("peer %s unreachable: %v", e.Role, e.Err)
	}
	return fmt.Sprintf("peer %s answered %d: %s", e.Role, e.Status, e.Message)
}

func (e *Error) Unwrap() error { return e.Err }

func IsUnreachable(err error) bool {
	var peerErr *Error
	return errors.As(err, &peerErr) && peerErr.Status == 0
}

func IsTimeout(err error) bool {
	var netErr net.Error
	return IsUnreachable(err) &&
		(errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()))
}

func StatusCode(err error) int {
	var peerErr *Error
	if errors.As(err, &peerErr) {
		return peerErr.Status
	}
	return 0
}

func NewClient(cfg config.Config) *Client {
	timeout := cfg.PeerTimeout
	if timeout <= 0 {
		timeout = config.DefaultPeerTimeoutMS * time.Millisecond
	}
	return &Client{
		urls: map[string]string{
			config.RoleCentral: cfg.PeerCentralURL,
			config.RoleFrag2:   cfg.PeerFrag2URL,
			config.RoleFrag3:   cfg.PeerFrag3URL,
		},
		secret:  cfg.ClusterSecret,
		timeout: timeout,
		http:    &http.Client{Timeout: timeout},
	}
}

func (c *Client) URL(role string) (string, error) {
	base, known := c.urls[role]
	if !known {
		return "", fmt.Errorf("unknown role %q: use central, frag2 or frag3", role)
	}
	if base == "" {
		return "", fmt.Errorf("no URL configured for %s: set PEER_%s_URL", role, strings.ToUpper(role))
	}
	return strings.TrimRight(base, "/"), nil
}

func (c *Client) newRequest(
	ctx context.Context, label, base, method, path string, body any,
) (*http.Request, error) {
	if method == "" || !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("need a method and a path starting with /, got %q %q", method, path)
	}
	reader, err := encodeBody(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return nil, fmt.Errorf("build request for %s: %w", label, err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.secret != "" {
		request.Header.Set(config.ClusterSecretHeader, c.secret)
	}
	return request, nil
}

func encodeBody(body any) (io.Reader, error) {
	if body == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode request body: %w", err)
	}
	return bytes.NewReader(encoded), nil
}

func (c *Client) Do(ctx context.Context, role, method, path string, body, out any) error {
	base, err := c.URL(role)
	if err != nil {
		return err
	}
	_, err = c.Send(ctx, role, base, method, path, body, out)
	return err
}

func (c *Client) Send(
	ctx context.Context, label, base, method, path string, body, out any,
) (int, error) {
	if base == "" {
		return 0, fmt.Errorf("no URL for %s", label)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := c.newRequest(ctx, label, strings.TrimRight(base, "/"), method, path, body)
	if err != nil {
		return 0, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return 0, &Error{Role: label, Err: err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return response.StatusCode, httpError(label, response)
	}
	return response.StatusCode, decodeResponse(label, response.Body, out)
}

func httpError(role string, response *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	var parsed struct {
		Error string `json:"error"`
	}
	message := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &parsed) == nil && parsed.Error != "" {
		message = parsed.Error
	}
	if message == "" {
		message = http.StatusText(response.StatusCode)
	}
	return &Error{Role: role, Status: response.StatusCode, Message: message}
}

func decodeResponse(role string, body io.Reader, out any) error {
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("decode response from %s: %w", role, err)
	}
	return nil
}

func (c *Client) Health(ctx context.Context, role string) error {
	return c.Do(ctx, role, http.MethodGet, "/healthz", nil, nil)
}

func (c *Client) Status(ctx context.Context, role string) (status.Status, error) {
	var result status.Status
	err := c.Do(ctx, role, http.MethodGet, "/api/status", nil, &result)
	return result, err
}

func (c *Client) SetDown(ctx context.Context, role string, down bool) error {
	path := "/admin/up"
	if down {
		path = "/admin/down"
	}
	return c.Do(ctx, role, http.MethodPost, path, nil, nil)
}

func (c *Client) Events(ctx context.Context, role string, limit int) ([]eventlog.Event, error) {
	var events []eventlog.Event
	path := fmt.Sprintf("/internal/events?limit=%d", limit)
	err := c.Do(ctx, role, http.MethodGet, path, nil, &events)
	return events, err
}
