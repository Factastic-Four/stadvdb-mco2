package peer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
)

const testSecret = "s3cret-value-123"

func testConfig(url string, timeout time.Duration) config.Config {
	return config.Config{
		PeerCentralURL: url, PeerFrag2URL: url + "/", PeerFrag3URL: "",
		ClusterSecret: testSecret, PeerTimeout: timeout,
	}
}

func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func closedServerURL(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	return url
}

func TestURL(t *testing.T) {
	client := NewClient(testConfig("http://central.test", time.Second))
	if got, err := client.URL("central"); err != nil || got != "http://central.test" {
		t.Errorf("central: got %q, %v", got, err)
	}
	if got, err := client.URL("frag2"); err != nil || got != "http://central.test" {
		t.Errorf("a trailing slash should be trimmed: got %q, %v", got, err)
	}
	if _, err := client.URL("frag3"); err == nil || !strings.Contains(err.Error(), "PEER_FRAG3_URL") {
		t.Errorf("an empty URL should name the env variable: %v", err)
	}
	for _, role := range []string{"mars", "", "CENTRAL"} {
		if _, err := client.URL(role); err == nil {
			t.Errorf("role %q should be rejected", role)
		}
	}
}

func TestNewClientAppliesTheTimeoutAndADefault(t *testing.T) {
	custom := NewClient(testConfig("http://x", 750*time.Millisecond))
	if custom.http.Timeout != 750*time.Millisecond {
		t.Errorf("timeout %v, want 750ms", custom.http.Timeout)
	}
	if got := NewClient(config.Config{}).http.Timeout; got != 2*time.Second {
		t.Errorf("default timeout %v, want 2s", got)
	}
}

func TestDoSendsJSONAndTheSecretAndDecodesTheAnswer(t *testing.T) {
	var gotBody map[string]any
	var gotHeader, gotType, gotMethod, gotPath string
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get(config.ClusterSecretHeader)
		gotType, gotMethod, gotPath = r.Header.Get("Content-Type"), r.Method, r.URL.Path
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.Write([]byte(`{"answer":42}`))
	})
	client := NewClient(testConfig(server.URL, time.Second))
	var out struct{ Answer int }
	err := client.Do(context.Background(), "central", "POST", "/internal/x",
		map[string]int{"n": 7}, &out)
	if err != nil || out.Answer != 42 {
		t.Fatalf("got %+v, %v", out, err)
	}
	if gotHeader != testSecret || gotType != "application/json" ||
		gotMethod != "POST" || gotPath != "/internal/x" || gotBody["n"] != 7.0 {
		t.Errorf("server saw %q %q %q %q %v", gotHeader, gotType, gotMethod, gotPath, gotBody)
	}
}

func TestDoOmitsTheHeaderWhenNoSecretIsSet(t *testing.T) {
	seen := "unset"
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get(config.ClusterSecretHeader)
	})
	cfg := testConfig(server.URL, time.Second)
	cfg.ClusterSecret = ""
	if err := NewClient(cfg).Health(context.Background(), "central"); err != nil || seen != "" {
		t.Errorf("got header %q, err %v", seen, err)
	}
}

func TestRefusedConnectionIsUnreachableNotAnHTTPError(t *testing.T) {
	client := NewClient(testConfig(closedServerURL(t), time.Second))
	err := client.Health(context.Background(), "central")
	if !IsUnreachable(err) || StatusCode(err) != 0 || IsTimeout(err) {
		t.Errorf("refused connection: unreachable=%v status=%d timeout=%v err=%v",
			IsUnreachable(err), StatusCode(err), IsTimeout(err), err)
	}
}

func TestHTTP500IsAStatusNotUnreachable(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"disk full"}`))
	})
	err := NewClient(testConfig(server.URL, time.Second)).Health(context.Background(), "central")
	if IsUnreachable(err) || StatusCode(err) != 500 || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("got unreachable=%v status=%d err=%v", IsUnreachable(err), StatusCode(err), err)
	}
}

func TestHTTPErrorMessages(t *testing.T) {
	bodies := map[string]string{
		`{"error":"nope"}`: "nope",
		"plain text":       "plain text",
		"":                 http.StatusText(http.StatusTeapot),
	}
	for body, want := range bodies {
		server := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTeapot)
			io.WriteString(w, body)
		})
		err := NewClient(testConfig(server.URL, time.Second)).Health(context.Background(), "central")
		var peerErr *Error
		if !errors.As(err, &peerErr) || peerErr.Message != want || peerErr.Status != 418 {
			t.Errorf("body %q: got %+v", body, peerErr)
		}
	}
}

func TestSlowServerTriggersTheTimeout(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
	})
	client := NewClient(testConfig(server.URL, 100*time.Millisecond))
	started := time.Now()
	err := client.Health(context.Background(), "central")
	if !IsUnreachable(err) || !IsTimeout(err) {
		t.Errorf("unreachable=%v timeout=%v err=%v", IsUnreachable(err), IsTimeout(err), err)
	}
	if elapsed := time.Since(started); elapsed > 350*time.Millisecond {
		t.Errorf("the call took %v, the timeout did not work", elapsed)
	}
}

func TestCancelledContextIsUnreachable(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := NewClient(testConfig(server.URL, time.Second)).Health(ctx, "central")
	if !IsUnreachable(err) {
		t.Errorf("got %v", err)
	}
}

func TestBadRoleAndBadArgumentsFailBeforeTheNetwork(t *testing.T) {
	client := NewClient(testConfig("http://unused.invalid", time.Second))
	cases := []struct{ role, method, path string }{
		{"mars", "GET", "/healthz"},
		{"frag3", "GET", "/healthz"},
		{"central", "", "/healthz"},
		{"central", "GET", "healthz"},
	}
	for _, c := range cases {
		err := client.Do(context.Background(), c.role, c.method, c.path, nil, nil)
		if err == nil || IsUnreachable(err) || StatusCode(err) != 0 {
			t.Errorf("%+v: got %v", c, err)
		}
	}
}

func TestBadJSONAnswerIsNeitherUnreachableNorAStatus(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "not json") })
	var out map[string]any
	err := NewClient(testConfig(server.URL, time.Second)).Do(
		context.Background(), "central", "GET", "/x", nil, &out)
	if err == nil || IsUnreachable(err) || StatusCode(err) != 0 {
		t.Errorf("got %v", err)
	}
}

func TestUnmarshalableBodyIsRejected(t *testing.T) {
	client := NewClient(testConfig("http://unused.invalid", time.Second))
	err := client.Do(context.Background(), "central", "POST", "/x", make(chan int), nil)
	if err == nil || IsUnreachable(err) {
		t.Errorf("got %v", err)
	}
}

func TestStatusDecodesTheSharedStruct(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"role":"frag2","node_id":"frag2","up":true,"db_ok":true,"row_count":9}`)
	})
	got, err := NewClient(testConfig(server.URL, time.Second)).Status(context.Background(), "central")
	if err != nil || got.Role != "frag2" || !got.Up || got.RowCount != 9 {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestSecretNeverAppearsInErrors(t *testing.T) {
	failing := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	})
	slow := serve(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	})
	urls := []string{closedServerURL(t), failing.URL, slow.URL, ""}
	for _, url := range urls {
		client := NewClient(testConfig(url, 100*time.Millisecond))
		errs := []error{
			client.Health(context.Background(), "central"),
			client.Health(context.Background(), "mars"),
			client.Health(context.Background(), "frag3"),
		}
		for _, err := range errs {
			if err != nil && strings.Contains(err.Error(), testSecret) {
				t.Errorf("an error leaks the secret: %v", err)
			}
		}
	}
}

func TestSetDownPostsToTheRightAdminPathWithTheSecret(t *testing.T) {
	var paths, methods, secrets []string
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		methods = append(methods, r.Method)
		secrets = append(secrets, r.Header.Get(config.ClusterSecretHeader))
	})
	client := NewClient(testConfig(server.URL, time.Second))
	if err := client.SetDown(context.Background(), "central", true); err != nil {
		t.Fatal(err)
	}
	if err := client.SetDown(context.Background(), "central", false); err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, ",") != "/admin/down,/admin/up" ||
		methods[0] != "POST" || secrets[0] != testSecret {
		t.Errorf("server saw %v %v %v", paths, methods, secrets)
	}
}

func TestSetDownReportsAnErrorStatus(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"nope"}`, http.StatusUnauthorized)
	})
	err := NewClient(testConfig(server.URL, time.Second)).SetDown(
		context.Background(), "central", true)
	if StatusCode(err) != http.StatusUnauthorized || IsUnreachable(err) {
		t.Errorf("got %v", err)
	}
}

func TestEventsDecodesTheListAndSendsTheLimit(t *testing.T) {
	var gotQuery string
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		io.WriteString(w, `[{"Time":"2025-07-04T10:00:00Z","Node":"frag2","Kind":"REPL",`+
			`"Message":"applied 7"}]`)
	})
	events, err := NewClient(testConfig(server.URL, time.Second)).Events(
		context.Background(), "central", 25)
	if err != nil || len(events) != 1 || events[0].Node != "frag2" ||
		events[0].Message != "applied 7" || gotQuery != "limit=25" {
		t.Errorf("got %+v, %v, query %q", events, err, gotQuery)
	}
}

func TestEventsOfAnUnreachablePeer(t *testing.T) {
	client := NewClient(testConfig(closedServerURL(t), time.Second))
	events, err := client.Events(context.Background(), "central", 10)
	if !IsUnreachable(err) || len(events) != 0 {
		t.Errorf("got %v, %v", events, err)
	}
}

func TestSendReturnsTheSuccessStatusAndWorksForAnyURL(t *testing.T) {
	var gotSecret string
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotSecret = r.Header.Get(config.ClusterSecretHeader)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"answer":1}`)
	})
	client := NewClient(testConfig("", time.Second))
	var out struct{ Answer int }
	code, err := client.Send(context.Background(), "x", server.URL+"/", "POST", "/a", nil, &out)
	if err != nil || code != http.StatusCreated || out.Answer != 1 || gotSecret != testSecret {
		t.Errorf("got %d, %v, %+v, secret %q", code, err, out, gotSecret)
	}
}

func TestSendReturnsTheErrorStatusAndRejectsAnEmptyURL(t *testing.T) {
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"conflict"}`, http.StatusConflict)
	})
	client := NewClient(testConfig("", time.Second))
	code, err := client.Send(context.Background(), "x", server.URL, "GET", "/a", nil, nil)
	if code != http.StatusConflict || StatusCode(err) != http.StatusConflict {
		t.Errorf("got %d, %v", code, err)
	}
	if code, err := client.Send(context.Background(), "x", "", "GET", "/a", nil, nil); err == nil ||
		code != 0 {
		t.Errorf("an empty URL should fail before the network: %d, %v", code, err)
	}
}
