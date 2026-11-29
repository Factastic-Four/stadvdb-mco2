package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/status"
)

const peerHost = "10.9.8.7"

var publicPages = []string{
	"/", "/?present=1", "/cluster", "/fragments/status", "/fragments/log", "/fragments/trips",
	"/fragments/trips?search=100&offset=10", "/fragments/cluster", "/fragments/cluster-log",
	"/fragments/conflicts",
}

func newPublicServer(t *testing.T) *Server {
	t.Helper()
	events, err := eventlog.NewLog("central", 20)
	if err != nil {
		t.Fatal(err)
	}
	events.Addf(eventlog.KindError, "leak %s at http://%s:8080/api/status", testSecret, peerHost)
	peerURL := "http://" + peerHost + ":8080"
	cfg := config.Config{
		ClusterSecret: testSecret, PeerCentralURL: peerURL,
		PeerFrag2URL: peerURL, PeerFrag3URL: peerURL,
	}
	peers := &fakePeers{results: map[string]status.Status{
		"central": upStatus("central"), "frag2": upStatus("frag2"),
		"frag3": {Role: "frag3"},
	}}
	server := newPagesAPI(t, cfg, &fakeLister{rows: rowsFrom(100, 3)}, peers)
	server.events = events
	server.down.Store(true)
	return server
}

func publicGet(h http.Handler, path string) *httptest.ResponseRecorder {
	return send(h, http.MethodGet, path, "")
}

func assertNothingPrivate(t *testing.T, path string, response *httptest.ResponseRecorder) {
	t.Helper()
	everything := response.Body.String() + fmt.Sprint(response.Header())
	if strings.Contains(everything, testSecret) || strings.Contains(everything, peerHost) {
		t.Errorf("%s exposes a private value", path)
	}
	if response.Header().Get("Cache-Control") != "no-store" ||
		response.Header().Get("X-Robots-Tag") != "noindex" {
		t.Errorf("%s lacks the public headers", path)
	}
}

func TestPublicRejectsEveryNonGetMethod(t *testing.T) {
	handler := newPublicServer(t).PublicHandler()
	methods := []string{
		http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch,
		http.MethodHead, http.MethodOptions,
	}
	for _, method := range methods {
		for _, path := range []string{"/", "/admin/down", "/api/trips"} {
			response := send(handler, method, path, "")
			if response.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s got %d", method, path, response.Code)
			}
			assertNothingPrivate(t, path, response)
		}
	}
}

func TestPublicHidesPrivateRoutes(t *testing.T) {
	handler := newPublicServer(t).PublicHandler()
	paths := []string{
		"/admin", "/admin/status", "/admin/down", "/admin/run-case/F1",
		"/admin/cluster/frag2/down", "/internal", "/internal/events", "/internal/state",
		"/internal/case-run", "/internal/trips/1", "/fragments/case-run", "/api/status",
		"/api/verify", "/healthz",
	}
	for _, path := range paths {
		response := publicGet(handler, path)
		if response.Code != http.StatusNotFound && response.Code != http.StatusServiceUnavailable {
			t.Errorf("%s got %d", path, response.Code)
		}
		assertNothingPrivate(t, path, response)
	}
}

func TestPublicHidesPrivateRoutesWhileUp(t *testing.T) {
	server := newPublicServer(t)
	server.down.Store(false)
	handler := server.PublicHandler()
	for _, path := range []string{"/admin/status", "/internal/events", "/fragments/case-run"} {
		if code := publicGet(handler, path).Code; code != http.StatusNotFound {
			t.Errorf("%s got %d", path, code)
		}
	}
}

func assertNoControls(t *testing.T, path, body string) {
	t.Helper()
	controls := []string{
		"hx-post", "hx-headers", "<form", ">Crash", ">Recover", "Run case", "case-run", "trip-forms",
	}
	for _, control := range controls {
		if strings.Contains(body, control) {
			t.Errorf("%s shows %q", path, control)
		}
	}
}

func TestPublicPagesWhileDownCarryNothingPrivateAndNoControls(t *testing.T) {
	handler := newPublicServer(t).PublicHandler()
	for _, path := range publicPages {
		response := publicGet(handler, path)
		if response.Code != http.StatusOK {
			t.Errorf("%s got %d", path, response.Code)
		}
		assertNothingPrivate(t, path, response)
		assertNoControls(t, path, response.Body.String())
	}
}

func TestPublicPagesWhileUpRedactPeerErrorsAndHideControls(t *testing.T) {
	server := newPublicServer(t)
	server.down.Store(false)
	leak := errors.New("Get http://" + peerHost + ":8080 with " + testSecret)
	peers := server.peers.(*fakePeers)
	peers.errs = map[string]error{"frag2": leak}
	peers.eventErrs = map[string]error{"frag2": leak}
	server.lister = &fakeLister{rows: rowsFrom(100, tripsPageSize+1), err: nil}
	handler := server.PublicHandler()
	for _, path := range []string{
		"/cluster", "/fragments/log", "/fragments/trips", "/fragments/cluster",
		"/fragments/cluster-log", "/fragments/conflicts",
	} {
		response := publicGet(handler, path)
		if response.Code != http.StatusOK {
			t.Errorf("%s got %d", path, response.Code)
		}
		assertNothingPrivate(t, path, response)
		assertNoControls(t, path, response.Body.String())
	}
	if !strings.Contains(publicGet(handler, "/fragments/cluster").Body.String(), redacted) {
		t.Error("the peer error should be shown with the address hidden")
	}
}

func TestStatusPanelOfAnUpNodeHasNoCrashButtonInPublic(t *testing.T) {
	server := newPublicServer(t)
	for public, want := range map[bool]bool{true: false, false: true} {
		response := httptest.NewRecorder()
		server.render(response, "status", statusView{
			Status: status.Status{Up: true, DBOK: true}, Public: public,
		})
		if strings.Contains(response.Body.String(), ">Crash") != want {
			t.Errorf("public=%v: the Crash button should be shown=%v", public, want)
		}
	}
}

func TestPublicMainPageShowsTheBanner(t *testing.T) {
	response := publicGet(newPublicServer(t).PublicHandler(), "/")
	body := response.Body.String()
	if response.Code != http.StatusOK || strings.Contains(body, "hx-headers") ||
		!strings.Contains(body, "Read-only view. Live data from the running cluster.") {
		t.Errorf("got %d", response.Code)
	}
}

func TestFullServerKeepsItsControls(t *testing.T) {
	server := newPublicServer(t)
	body := publicGet(server.Handler(), "/").Body.String()
	for _, want := range []string{"hx-headers", "Run case", "Recover", "<form"} {
		if !strings.Contains(body, want) {
			t.Errorf("the full page lost %q", want)
		}
	}
	if strings.Contains(body, "Read-only view") {
		t.Error("the full page must not show the banner")
	}
}

func TestRateLimitIsPerClientAndRefills(t *testing.T) {
	now := time.Unix(0, 0)
	limiter := newRateLimiter(10, 2, func() time.Time { return now })
	if !limiter.allow("a") || !limiter.allow("a") || limiter.allow("a") {
		t.Error("the burst is two requests")
	}
	if !limiter.allow("b") {
		t.Error("another client has its own bucket")
	}
	now = now.Add(100 * time.Millisecond)
	if !limiter.allow("a") || limiter.allow("a") {
		t.Error("one token refills every 100 ms")
	}
}

func TestPublicAnswers429OverTheRate(t *testing.T) {
	handler := newPublicServer(t).PublicHandler()
	limited := 0
	for range publicBurst * 2 {
		if publicGet(handler, "/").Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Error("nothing was limited")
	}
}

func TestConcurrencyCapAnswers503(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	handler := limitConcurrency(1, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		entered <- struct{}{}
		<-release
	}))
	finished := make(chan struct{})
	go func() {
		publicGet(handler, "/")
		close(finished)
	}()
	<-entered
	if code := publicGet(handler, "/").Code; code != http.StatusServiceUnavailable {
		t.Errorf("got %d", code)
	}
	close(release)
	<-finished
}
