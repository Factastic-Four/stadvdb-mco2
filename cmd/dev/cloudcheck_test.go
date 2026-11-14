package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func okPing(context.Context, string) error { return nil }

func failPing(_ context.Context, dsn string) error {
	return errors.New("dial failed for " + dsn)
}

func TestCheckSecret(t *testing.T) {
	bad := []string{"", "CHANGE_ME_before_deploying", "dev-cluster-secret", "short"}
	for _, secret := range bad {
		result := checkSecret(secret)
		if result.ok || result.hint == "" {
			t.Errorf("%q should fail with a hint: %+v", secret, result)
		}
	}
	good := checkSecret("a-long-random-value-1234")
	if !good.ok || strings.Contains(good.detail, "random") {
		t.Errorf("a real secret should pass without being printed: %+v", good)
	}
}

func TestCheckDatabase(t *testing.T) {
	if result := checkDatabase(context.Background(), "dsn", okPing); !result.ok {
		t.Errorf("got %+v", result)
	}
	result := checkDatabase(context.Background(), "root:topsecret@tcp(h)/db", failPing)
	if result.ok || result.hint == "" || strings.Contains(result.detail, "topsecret") {
		t.Errorf("a failure needs a hint and must hide the DSN: %+v", result)
	}
	if result := checkDatabase(context.Background(), "", okPing); result.ok {
		t.Error("an empty DSN should fail")
	}
}

func healthServer(t *testing.T, code int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func closedURL(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	return url
}

func getterFor(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestCheckPeerOutcomes(t *testing.T) {
	healthy, broken, closed := healthServer(t, 200), healthServer(t, 500), closedURL(t)
	get := getterFor(map[string]string{
		"PEER_CENTRAL_URL": healthy, "PEER_FRAG2_URL": broken, "PEER_FRAG3_URL": closed,
	})
	client, err := peerClientFrom(get)
	if err != nil {
		t.Fatal(err)
	}
	if result := checkPeer(context.Background(), client, "central"); !result.ok {
		t.Errorf("healthy peer: %+v", result)
	}
	answered := checkPeer(context.Background(), client, "frag2")
	if answered.ok || !strings.Contains(answered.hint, "error") {
		t.Errorf("a 500 should fail with a log hint: %+v", answered)
	}
	refused := checkPeer(context.Background(), client, "frag3")
	if refused.ok || !strings.Contains(refused.hint, "/healthz") {
		t.Errorf("a refused connection should hint at curl and the firewall: %+v", refused)
	}
}

func TestCheckPeerWithAMissingURL(t *testing.T) {
	client, err := peerClientFrom(getterFor(nil))
	if err != nil {
		t.Fatal(err)
	}
	result := checkPeer(context.Background(), client, "frag2")
	if result.ok || !strings.Contains(result.hint, "PEER_FRAG2_URL") {
		t.Errorf("got %+v", result)
	}
}

func TestPeerClientRejectsABadTimeout(t *testing.T) {
	if _, err := peerClientFrom(getterFor(map[string]string{"PEER_TIMEOUT_MS": "5"})); err == nil {
		t.Error("a timeout below the minimum should be rejected")
	}
	results := runChecks(context.Background(), getterFor(map[string]string{"PEER_TIMEOUT_MS": "x"}),
		okPing)
	if len(results) != 1 || results[0].ok {
		t.Errorf("got %+v", results)
	}
}

func TestRunChecksAllPass(t *testing.T) {
	url := healthServer(t, 200)
	get := getterFor(map[string]string{
		"CLUSTER_SECRET": "a-long-random-value-1234", "DATABASE_DSN": "dsn",
		"PEER_CENTRAL_URL": url, "PEER_FRAG2_URL": url, "PEER_FRAG3_URL": url,
	})
	results := runChecks(context.Background(), get, okPing)
	if len(results) != 5 || !printChecks(results) {
		t.Errorf("got %+v", results)
	}
}

func TestRunChecksOneFailureFailsTheWholeCheck(t *testing.T) {
	url := healthServer(t, 200)
	get := getterFor(map[string]string{
		"CLUSTER_SECRET": "a-long-random-value-1234", "DATABASE_DSN": "dsn",
		"PEER_CENTRAL_URL": url, "PEER_FRAG2_URL": url, "PEER_FRAG3_URL": closedURL(t),
	})
	results := runChecks(context.Background(), get, okPing)
	if printChecks(results) {
		t.Error("an unreachable peer must fail the check")
	}
	failed := 0
	for _, result := range results {
		if !result.ok {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("exactly one check should fail, got %d", failed)
	}
}

func TestSourceForAnExplicitFileBeatsTheEnvironment(t *testing.T) {
	t.Setenv("CLOUDCHECK_TEST_KEY", "from-env")
	path := filepath.Join(t.TempDir(), "node.env")
	content := "CLOUDCHECK_TEST_KEY=from-file\nDATABASE_DSN=\"root:pw@tcp(h)/db?parseTime=true\"\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	get, err := sourceFor(path)
	if err != nil || get("CLOUDCHECK_TEST_KEY") != "from-file" ||
		get("DATABASE_DSN") != "root:pw@tcp(h)/db?parseTime=true" {
		t.Errorf("got %q, %v", get("CLOUDCHECK_TEST_KEY"), err)
	}
	if _, err := sourceFor(filepath.Join(t.TempDir(), "missing.env")); err == nil {
		t.Error("a missing file should be reported")
	}
}

func TestCloudcheckExitsNonZeroWhenAnythingFails(t *testing.T) {
	dsn := closedMySQLDSN(t)
	url := healthServer(t, 200)
	path := filepath.Join(t.TempDir(), "node.env")
	content := "CLUSTER_SECRET=a-long-random-value-1234\nDATABASE_DSN=" + dsn + "\n" +
		"PEER_CENTRAL_URL=" + url + "\nPEER_FRAG2_URL=" + url + "\nPEER_FRAG3_URL=" + url + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"cloudcheck", path}); code != 1 {
		t.Errorf("a refused database should give exit code 1, got %d", code)
	}
	if code := run([]string{"cloudcheck", filepath.Join(t.TempDir(), "nope.env")}); code != 1 {
		t.Errorf("a missing env file should give exit code 1, got %d", code)
	}
}

func TestRunArgumentCountsForCloudcheck(t *testing.T) {
	if code := run([]string{"cloudcheck", "a", "b"}); code != 2 {
		t.Errorf("two extra arguments: exit code %d, want 2", code)
	}
	if code := run([]string{"nuke", "extra"}); code != 2 {
		t.Errorf("an extra argument to nuke: exit code %d, want 2", code)
	}
}
