package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/status"
)

const (
	crashToken = "crash-token-for-tests"
	shortCrash = 80 * time.Millisecond
)

func newCrashServer(t *testing.T, token string, lasts time.Duration) (*Server, *fakePeers) {
	t.Helper()
	peers := &fakePeers{results: map[string]status.Status{
		"central": upStatus("central"), "frag2": upStatus("frag2"), "frag3": upStatus("frag3"),
	}}
	cfg := config.Config{ClusterSecret: testSecret, PublicCrashToken: token, PublicCrashFor: lasts}
	server := newPagesAPI(t, cfg, &fakeLister{}, peers)
	events, err := eventlog.NewLog("central", 50)
	if err != nil {
		t.Fatal(err)
	}
	server.events = events
	stopRecoveryAtCleanup(t, server)
	return server, peers
}

func postToken(h http.Handler, ip, token string) *httptest.ResponseRecorder {
	form := url.Values{"token": {token}}.Encode()
	request := httptest.NewRequest(http.MethodPost, crashPath, strings.NewReader(form))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.RemoteAddr = ip + ":5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, request)
	return rec
}

func expectCode(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Errorf("got %d %q, want %d", rec.Code, rec.Body.String(), want)
	}
}

func waitUntilUp(t *testing.T, server *Server) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for server.Down() {
		if time.Now().After(deadline) {
			t.Fatal("the node did not recover by itself")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWithoutATokenThereIsNoCrash(t *testing.T) {
	server, _ := newCrashServer(t, "", time.Minute)
	handler := server.PublicHandler()
	expectCode(t, postToken(handler, "10.0.0.1", ""), http.StatusNotFound)
	expectCode(t, publicGet(handler, crashPath), http.StatusNotFound)
	body := publicGet(handler, "/fragments/trips").Body.String()
	server.down.Store(true)
	body += publicGet(handler, "/").Body.String()
	if strings.Contains(body, "public-crash") || strings.Contains(body, "<form") {
		t.Error("the Crash control must be hidden")
	}
}

func TestOnlyPostReachesTheCrash(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, time.Minute)
	handler := server.PublicHandler()
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		path := crashPath + "?token=" + crashToken
		expectCode(t, send(handler, method, path, ""), http.StatusMethodNotAllowed)
	}
	expectCode(t, send(handler, http.MethodPost, "/", ""), http.StatusMethodNotAllowed)
	expectCode(t, send(handler, http.MethodPost, "/admin/down", ""), http.StatusMethodNotAllowed)
	if server.Down() {
		t.Error("nothing may crash the node")
	}
}

func TestATokenInTheAddressIsIgnored(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, time.Minute)
	rec := send(server.PublicHandler(), http.MethodPost, crashPath+"?token="+crashToken, "")
	expectCode(t, rec, http.StatusForbidden)
}

func TestWrongTokenDoesNothing(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, time.Minute)
	expectCode(t, postToken(server.PublicHandler(), "10.0.0.1", "nope"), http.StatusForbidden)
	if server.Down() {
		t.Error("a wrong token must not crash the node")
	}
}

func TestRightTokenCrashesAndRecoversByItself(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, shortCrash)
	expectCode(t, postToken(server.PublicHandler(), "10.0.0.1", crashToken), http.StatusOK)
	if !server.Down() {
		t.Fatal("the node should be down")
	}
	waitUntilUp(t, server)
}

func TestTheTimerLeavesALaterManualCrashDown(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, shortCrash)
	expectCode(t, postToken(server.PublicHandler(), "10.0.0.1", crashToken), http.StatusOK)
	full := server.Handler()
	for _, path := range []string{"/admin/up", "/admin/down"} {
		expectCode(t, sendWithSecret(full, http.MethodPost, path, testSecret), http.StatusOK)
	}
	time.Sleep(3 * shortCrash)
	if !server.Down() {
		t.Error("the manual crash must stay down")
	}
}

func TestTheTimerLeavesARepeatedManualCrashDown(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, shortCrash)
	expectCode(t, postToken(server.PublicHandler(), "10.0.0.1", crashToken), http.StatusOK)
	server.setDown(true)
	time.Sleep(3 * shortCrash)
	if !server.Down() {
		t.Error("a manual crash during the public one must stay down")
	}
}

func TestSecondCrashIsBlocked(t *testing.T) {
	server, peers := newCrashServer(t, crashToken, time.Minute)
	handler := server.PublicHandler()
	peers.results["frag2"] = status.Status{Role: "frag2"}
	rec := postToken(handler, "10.0.0.1", crashToken)
	expectCode(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "frag2 is already down") || server.Down() {
		t.Errorf("got %q", rec.Body.String())
	}
	peers.results["frag2"] = upStatus("frag2")
	expectCode(t, postToken(handler, "10.0.0.1", crashToken), http.StatusOK)
	rec = postToken(handler, "10.0.0.2", crashToken)
	expectCode(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "already down") {
		t.Errorf("got %q", rec.Body.String())
	}
}

func TestUnconfirmedNodeBlocksTheCrash(t *testing.T) {
	server, peers := newCrashServer(t, crashToken, time.Minute)
	peers.errs = map[string]error{"frag3": http.ErrServerClosed}
	expectCode(t, postToken(server.PublicHandler(), "10.0.0.1", crashToken), http.StatusConflict)
	if server.Down() {
		t.Error("an unknown node state must block the crash")
	}
}

func TestOneCrashPerMinutePerAddress(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, shortCrash)
	handler := server.PublicHandler()
	expectCode(t, postToken(handler, "10.0.0.1", crashToken), http.StatusOK)
	waitUntilUp(t, server)
	expectCode(t, postToken(handler, "10.0.0.1", crashToken), http.StatusTooManyRequests)
	expectCode(t, postToken(handler, "10.0.0.2", crashToken), http.StatusOK)
}

func TestFiveWrongTokensThen429(t *testing.T) {
	server, _ := newCrashServer(t, crashToken, time.Minute)
	handler := server.PublicHandler()
	for range wrongPerWindow {
		expectCode(t, postToken(handler, "10.0.0.1", "nope"), http.StatusForbidden)
	}
	expectCode(t, postToken(handler, "10.0.0.1", "nope"), http.StatusTooManyRequests)
	expectCode(t, postToken(handler, "10.0.0.1", crashToken), http.StatusTooManyRequests)
	expectCode(t, postToken(handler, "10.0.0.2", "nope"), http.StatusForbidden)
}

func TestTheWindowSlides(t *testing.T) {
	now := time.Unix(0, 0)
	counter := newWindowCounter(1, func() time.Time { return now })
	counter.add("a")
	if !counter.full("a") || counter.full("b") {
		t.Error("one hit fills only that address")
	}
	now = now.Add(crashWindow)
	if counter.full("a") {
		t.Error("the hit should have expired")
	}
}

func TestTheTokenIsNeverLoggedOrRendered(t *testing.T) {
	var written bytes.Buffer
	log.SetOutput(&written)
	defer log.SetOutput(os.Stderr)
	server, _ := newCrashServer(t, crashToken, time.Minute)
	handler := server.PublicHandler()
	seen := postToken(handler, "10.0.0.1", crashToken+"x").Body.String()
	seen += postToken(handler, "10.0.0.1", crashToken).Body.String()
	for _, path := range []string{"/", "/fragments/log"} {
		seen += publicGet(handler, path).Body.String()
	}
	if strings.Contains(seen, crashToken) || strings.Contains(written.String(), crashToken) {
		t.Error("the token leaked")
	}
	for _, want := range []string{"refused: ip=10.0.0.1", "public crash: ip=10.0.0.1"} {
		if !strings.Contains(written.String(), want) {
			t.Errorf("the log is missing %q", want)
		}
	}
	if strings.Contains(seen, "10.0.0.1") || !strings.Contains(seen, "public-crash") {
		t.Error("the page should offer the control and show no address")
	}
	if strings.Contains(seen, testSecret) || strings.Contains(seen, "/admin/") {
		t.Error("the page exposes the secret or an admin control")
	}
}
