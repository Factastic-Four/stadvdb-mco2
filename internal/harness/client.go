package harness

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/status"
)

const maxHoldMS = 10000

type Trip struct {
	TripID         int64   `json:"trip_id"`
	TaxiType       int     `json:"taxi_type"`
	PickupDatetime string  `json:"pickup_datetime"`
	PULocationID   int     `json:"pu_location_id"`
	FareAmount     float64 `json:"fare_amount"`
	PickupMonth    int     `json:"pickup_month"`
	Version        int     `json:"version"`
	UpdatedAt      string  `json:"updated_at"`
}

type Body struct {
	Trip       *Trip  `json:"trip"`
	Reads      []Trip `json:"reads"`
	Version    int    `json:"version"`
	Node       string `json:"node"`
	Isolation  string `json:"isolation"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error"`
}

type Response struct {
	StatusCode  int
	Body        Body
	Error       string
	Duration    time.Duration
	Unreachable bool
	TimedOut    bool
}

func (r Response) OK() bool {
	return r.Error == "" && r.StatusCode >= 200 && r.StatusCode <= 299
}

func (r Response) IsDeadlock() bool {
	return r.StatusCode == http.StatusConflict && strings.Contains(r.Error, "1213")
}

func (r Response) IsLockTimeout() bool {
	return r.StatusCode == http.StatusConflict && strings.Contains(r.Error, "1205")
}

func (r Response) Err() error {
	if r.OK() {
		return nil
	}
	if r.Unreachable {
		return fmt.Errorf("node unreachable: %s", r.Error)
	}
	return fmt.Errorf("status %d: %s", r.StatusCode, r.Error)
}

type Client struct {
	peer *peer.Client
}

func NewClient(secret string, timeout time.Duration) *Client {
	cfg := config.Config{ClusterSecret: secret, PeerTimeout: timeout}
	return &Client{peer: peer.NewClient(cfg)}
}

func checkCall(tripID int64, isolation string, holdMS int) error {
	if tripID < 1 {
		return fmt.Errorf("trip id must be positive, got %d", tripID)
	}
	if _, err := db.ParseIsolation(isolation); err != nil {
		return err
	}
	if holdMS < 0 || holdMS > maxHoldMS {
		return fmt.Errorf("hold_ms must be from 0 to %d, got %d", maxHoldMS, holdMS)
	}
	return nil
}

func tripQuery(isolation string, holdMS int) string {
	values := url.Values{}
	values.Set("isolation", isolation)
	values.Set("hold_ms", strconv.Itoa(holdMS))
	// The test cases count every deadlock, so the node must not retry for them.
	values.Set("retry", "false")
	return "?" + values.Encode()
}

func (c *Client) send(
	ctx context.Context, nodeURL, method, path string, body any, out any,
) (int, time.Duration, error) {
	started := time.Now()
	code, err := c.peer.Send(ctx, nodeURL, nodeURL, method, path, body, out)
	return code, time.Since(started), err
}

func buildResponse(code int, err error, elapsed time.Duration, parsed Body) Response {
	response := Response{StatusCode: code, Body: parsed, Duration: elapsed}
	if err == nil {
		return response
	}
	var peerErr *peer.Error
	response.Error = err.Error()
	if errors.As(err, &peerErr) && peerErr.Status > 0 {
		response.Error = peerErr.Message
	}
	response.Unreachable = peer.IsUnreachable(err)
	response.TimedOut = peer.IsTimeout(err)
	return response
}

func (c *Client) call(ctx context.Context, nodeURL, method, path string, body any) Response {
	var parsed Body
	code, elapsed, err := c.send(ctx, nodeURL, method, path, body, &parsed)
	return buildResponse(code, err, elapsed, parsed)
}

func (c *Client) tripCall(
	ctx context.Context, nodeURL string, tripID int64, action, isolation string,
	holdMS int, body any,
) Response {
	if err := checkCall(tripID, isolation, holdMS); err != nil {
		return Response{Error: err.Error()}
	}
	path := fmt.Sprintf("/api/trips/%d/%s%s", tripID, action, tripQuery(isolation, holdMS))
	return c.call(ctx, nodeURL, http.MethodPost, path, body)
}

func (c *Client) Read(
	ctx context.Context, nodeURL string, tripID int64, isolation string, holdMS int,
) Response {
	return c.tripCall(ctx, nodeURL, tripID, "read", isolation, holdMS, nil)
}

// ReadTwice asks for two reads in one transaction, with the hold between them.
func (c *Client) ReadTwice(
	ctx context.Context, nodeURL string, tripID int64, isolation string, holdMS int,
) Response {
	if err := checkCall(tripID, isolation, holdMS); err != nil {
		return Response{Error: err.Error()}
	}
	path := fmt.Sprintf("/api/trips/%d/read%s&reads=2", tripID, tripQuery(isolation, holdMS))
	return c.call(ctx, nodeURL, http.MethodPost, path, nil)
}

func (c *Client) Update(
	ctx context.Context, nodeURL string, tripID int64, isolation string, holdMS int,
	fields map[string]any,
) Response {
	return c.tripCall(ctx, nodeURL, tripID, "update", isolation, holdMS, fields)
}

// UpdateWithLock updates a trip with no hold and says whether the node takes the row lock.
func (c *Client) UpdateWithLock(
	ctx context.Context, nodeURL string, tripID int64, isolation string, lock bool,
	fields map[string]any,
) Response {
	if err := checkCall(tripID, isolation, 0); err != nil {
		return Response{Error: err.Error()}
	}
	path := fmt.Sprintf("/api/trips/%d/update%s&lock=%t", tripID, tripQuery(isolation, 0), lock)
	return c.call(ctx, nodeURL, http.MethodPost, path, fields)
}

func (c *Client) Delete(
	ctx context.Context, nodeURL string, tripID int64, isolation string, holdMS int,
) Response {
	return c.tripCall(ctx, nodeURL, tripID, "delete", isolation, holdMS, nil)
}

func (c *Client) Insert(
	ctx context.Context, nodeURL, isolation string, holdMS int, trip map[string]any,
) Response {
	if err := checkCall(1, isolation, holdMS); err != nil {
		return Response{Error: err.Error()}
	}
	return c.call(ctx, nodeURL, http.MethodPost, "/api/trips"+tripQuery(isolation, holdMS), trip)
}

func (c *Client) GetTrip(ctx context.Context, nodeURL string, tripID int64) Response {
	if tripID < 1 {
		return Response{Error: fmt.Sprintf("trip id must be positive, got %d", tripID)}
	}
	return c.call(ctx, nodeURL, http.MethodGet, fmt.Sprintf("/internal/trips/%d", tripID), nil)
}

func (c *Client) Status(ctx context.Context, nodeURL string) (status.Status, Response) {
	var result status.Status
	code, elapsed, err := c.send(ctx, nodeURL, http.MethodGet, "/api/status", nil, &result)
	return result, buildResponse(code, err, elapsed, Body{})
}

func (c *Client) AdminDown(ctx context.Context, nodeURL string) Response {
	return c.call(ctx, nodeURL, http.MethodPost, "/admin/down", nil)
}

func (c *Client) AdminUp(ctx context.Context, nodeURL string) Response {
	return c.call(ctx, nodeURL, http.MethodPost, "/admin/up", nil)
}
