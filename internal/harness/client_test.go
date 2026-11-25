package harness

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
)

const testSecret = "harness-secret-1"

type seen struct {
	method, path, query, secret, body string
}

func recordingServer(
	t *testing.T, status int, reply string,
) (*httptest.Server, *seen, *atomic.Int32) {
	t.Helper()
	var last seen
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		last = seen{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get(config.ClusterSecretHeader),
			string(raw)}
		calls.Add(1)
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	t.Cleanup(server.Close)
	return server, &last, &calls
}

func newTestClient() *Client { return NewClient(testSecret, 2*time.Second) }

const tripReply = `{"trip":{"trip_id":5,"taxi_type":1,"pickup_datetime":"2025-01-02 03:04:05",` +
	`"pu_location_id":9,"fare_amount":12.5,"pickup_month":1,"version":3,"updated_at":"x"},` +
	`"version":3,"node":"frag2","isolation":"READ COMMITTED","duration_ms":7}`

func TestReadSendsTheRightRequestAndParsesTheAnswer(t *testing.T) {
	server, last, _ := recordingServer(t, 200, tripReply)
	response := newTestClient().Read(context.Background(), server.URL, 5, "rc", 250)
	if !response.OK() || response.StatusCode != 200 || response.Body.Version != 3 ||
		response.Body.Trip == nil || response.Body.Trip.FareAmount != 12.5 ||
		response.Body.Node != "frag2" || response.Duration <= 0 {
		t.Fatalf("got %+v", response)
	}
	if last.method != "POST" || last.path != "/api/trips/5/read" ||
		last.query != "hold_ms=250&isolation=rc&retry=false" || last.secret != testSecret {
		t.Errorf("server saw %+v", last)
	}
}

func TestUpdateDeleteAndInsertPaths(t *testing.T) {
	server, last, _ := recordingServer(t, 200, tripReply)
	client := newTestClient()
	ctx := context.Background()
	client.Update(ctx, server.URL, 8, "RR", 0, map[string]any{"fare_amount": 20.5})
	if last.path != "/api/trips/8/update" || !strings.Contains(last.body, `"fare_amount":20.5`) {
		t.Errorf("update: %+v", last)
	}
	client.Delete(ctx, server.URL, 8, "SER", 100)
	if last.path != "/api/trips/8/delete" || last.query != "hold_ms=100&isolation=SER&retry=false" {
		t.Errorf("delete: %+v", last)
	}
	client.Insert(ctx, server.URL, "RU", 0, map[string]any{"taxi_type": 2})
	if last.path != "/api/trips" || !strings.Contains(last.body, `"taxi_type":2`) {
		t.Errorf("insert: %+v", last)
	}
	client.GetTrip(ctx, server.URL, 11)
	if last.method != "GET" || last.path != "/internal/trips/11" {
		t.Errorf("peek: %+v", last)
	}
}

func TestBadArgumentsFailBeforeTheNetwork(t *testing.T) {
	server, _, calls := recordingServer(t, 200, tripReply)
	client := newTestClient()
	ctx := context.Background()
	responses := []Response{
		client.Read(ctx, server.URL, 0, "RC", 0),
		client.Read(ctx, server.URL, 1, "snapshot", 0),
		client.Read(ctx, server.URL, 1, "RC", -1),
		client.Update(ctx, server.URL, 1, "RC", maxHoldMS+1, nil),
		client.Delete(ctx, server.URL, -3, "RC", 0),
		client.Insert(ctx, server.URL, "", 0, nil),
		client.GetTrip(ctx, server.URL, 0),
	}
	for index, response := range responses {
		if response.OK() || response.Error == "" || response.Unreachable || response.StatusCode != 0 {
			t.Errorf("call %d should fail locally: %+v", index, response)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("%d requests reached the server", calls.Load())
	}
}

func TestConflictsAreRecognised(t *testing.T) {
	deadlock, _, _ := recordingServer(t, 409,
		`{"error":"Error 1213 (40001): Deadlock found when trying to get lock"}`)
	timeout, _, _ := recordingServer(t, 409,
		`{"error":"Error 1205 (HY000): Lock wait timeout exceeded"}`)
	other, _, _ := recordingServer(t, 500, `{"error":"Error 1213 in a 500 is not a conflict"}`)
	client := newTestClient()
	ctx := context.Background()
	first := client.Read(ctx, deadlock.URL, 1, "RC", 0)
	second := client.Read(ctx, timeout.URL, 1, "RC", 0)
	third := client.Read(ctx, other.URL, 1, "RC", 0)
	if !first.IsDeadlock() || first.IsLockTimeout() || first.OK() || first.Err() == nil {
		t.Errorf("deadlock not recognised: %+v", first)
	}
	if !second.IsLockTimeout() || second.IsDeadlock() {
		t.Errorf("lock timeout not recognised: %+v", second)
	}
	if third.IsDeadlock() || third.IsLockTimeout() || third.StatusCode != 500 {
		t.Errorf("a 500 must not count as a conflict: %+v", third)
	}
}

func TestUnreachableNodeIsFlagged(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	response := newTestClient().Read(context.Background(), url, 1, "RC", 0)
	if !response.Unreachable || response.StatusCode != 0 || response.OK() || response.Err() == nil {
		t.Errorf("got %+v", response)
	}
}

func TestSlowNodeTimesOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
	}))
	defer server.Close()
	client := NewClient(testSecret, 100*time.Millisecond)
	response := client.Read(context.Background(), server.URL, 1, "RC", 0)
	if !response.Unreachable || response.Duration > 350*time.Millisecond {
		t.Errorf("the timeout did not work: %+v", response)
	}
}

func TestStatusAndAdminCalls(t *testing.T) {
	server, last, _ := recordingServer(t, 200,
		`{"role":"frag3","up":true,"db_ok":true,"row_count":42,"pending_outbox":2}`)
	client := newTestClient()
	result, response := client.Status(context.Background(), server.URL)
	if !response.OK() || result.RowCount != 42 || result.PendingOutbox != 2 ||
		last.path != "/api/status" || last.method != "GET" {
		t.Errorf("got %+v %+v %+v", result, response, last)
	}
	client.AdminDown(context.Background(), server.URL)
	if last.method != "POST" || last.path != "/admin/down" || last.secret != testSecret {
		t.Errorf("down: %+v", last)
	}
	client.AdminUp(context.Background(), server.URL)
	if last.path != "/admin/up" {
		t.Errorf("up: %+v", last)
	}
}

func TestNoSecretMeansNoHeader(t *testing.T) {
	server, last, _ := recordingServer(t, 200, tripReply)
	NewClient("", time.Second).Read(context.Background(), server.URL, 1, "RC", 0)
	if last.secret != "" {
		t.Errorf("a header was sent: %q", last.secret)
	}
}

func TestSecretNeverAppearsInResponseErrors(t *testing.T) {
	server, _, _ := recordingServer(t, 401, `{"error":"missing or wrong cluster secret"}`)
	response := newTestClient().Read(context.Background(), server.URL, 1, "RC", 0)
	encoded, _ := json.Marshal(response)
	if strings.Contains(string(encoded), testSecret) || response.StatusCode != 401 {
		t.Errorf("got %s", encoded)
	}
}
