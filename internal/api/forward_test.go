package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/testdb"
	"stadvdb-mco2/internal/web"
)

const (
	updateBody  = `{"fare_amount":20}`
	updatePath  = "/api/trips/42/update?isolation=RR&hold_ms=5"
	readPath    = "/api/trips/42/read"
	peerAnswers = `{"version":7,"node":"peer"}`
	peerTimeout = 200 * time.Millisecond
	slowPath    = "/api/trips/42/update?hold_ms=3000"
)

type fakePeer struct {
	url      string
	mu       sync.Mutex
	requests []*http.Request
	bodies   []string
}

func (p *fakePeer) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func startPeer(t *testing.T, reply http.HandlerFunc) *fakePeer {
	t.Helper()
	p := &fakePeer{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.requests = append(p.requests, r)
		p.bodies = append(p.bodies, string(body))
		p.mu.Unlock()
		reply(w, r)
	}))
	t.Cleanup(server.Close)
	p.url = server.URL
	return p
}

func answering(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, peerAnswers)
	}
}

func hangingPeer(t *testing.T) *fakePeer {
	t.Helper()
	release := make(chan struct{})
	p := startPeer(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	return p
}

func deadURL() string {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	return server.URL
}

func forwardingAPI(
	t *testing.T, store Store, central, owner string, changes ...func(*config.Config),
) http.Handler {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Role: config.RoleFrag2, NodeID: "frag2", DefaultIsolation: "RC",
		ClusterSecret: testSecret, PeerTimeout: peerTimeout, LockWait: 100 * time.Millisecond,
		PeerCentralURL: central, PeerFrag3URL: owner,
	}
	for _, change := range changes {
		change(&cfg)
	}
	return New(cfg, nil, tmpl, nil).WithStore(store).Handler()
}

func TestForwardToCentralSendsTheSameRequest(t *testing.T) {
	central, owner := startPeer(t, answering(http.StatusConflict)), startPeer(t, answering(200))
	store := &fakeStore{}
	rec := send(forwardingAPI(t, store, central.url, owner.url), "POST", updatePath, updateBody)
	if rec.Code != http.StatusConflict || rec.Body.String() != peerAnswers {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if central.calls() != 1 || owner.calls() != 0 || store.calls != 0 {
		t.Fatalf("calls: central %d owner %d store %d", central.calls(), owner.calls(), store.calls)
	}
	got := central.requests[0]
	if got.URL.RequestURI() != updatePath || central.bodies[0] != updateBody {
		t.Errorf("forwarded %s %q", got.URL.RequestURI(), central.bodies[0])
	}
	if got.Header.Get(config.ClusterSecretHeader) != testSecret ||
		got.Header.Get(forwardedHeader) != config.RoleFrag2 {
		t.Errorf("headers %v", got.Header)
	}
}

func TestCentralDownFallsBackToTheOwner(t *testing.T) {
	cases := map[string]string{
		"refused":         deadURL(),
		"simulated crash": startPeer(t, answering(http.StatusServiceUnavailable)).url,
	}
	for name, central := range cases {
		for _, path := range []string{updatePath, readPath} {
			owner := startPeer(t, answering(200))
			h := forwardingAPI(t, &fakeStore{}, central, owner.url)
			rec := send(h, "POST", path, updateBody)
			if rec.Code != 200 || owner.calls() != 1 || owner.bodies[0] != updateBody {
				t.Errorf("%s %s: got %d, owner calls %d", name, path, rec.Code, owner.calls())
			}
		}
	}
}

func TestBothDownGives503(t *testing.T) {
	h := forwardingAPI(t, &fakeStore{}, deadURL(), deadURL())
	for _, path := range []string{updatePath, readPath, "/api/trips/42/delete"} {
		rec := send(h, "POST", path, updateBody)
		if rec.Code != http.StatusServiceUnavailable || decode(t, rec)["error"] == nil {
			t.Errorf("%s: got %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestCentralTimeoutOnAWriteGives504AndSkipsTheOwner(t *testing.T) {
	central, owner := hangingPeer(t), startPeer(t, answering(200))
	h := forwardingAPI(t, &fakeStore{}, central.url, owner.url)
	rec := send(h, "POST", updatePath, updateBody)
	if rec.Code != http.StatusGatewayTimeout || owner.calls() != 0 || central.calls() != 1 {
		t.Errorf("got %d, central %d owner %d", rec.Code, central.calls(), owner.calls())
	}
}

func TestCentralTimeoutOnAReadAsksTheOwner(t *testing.T) {
	central, owner := hangingPeer(t), startPeer(t, answering(200))
	rec := send(forwardingAPI(t, &fakeStore{}, central.url, owner.url), "POST", readPath, "")
	if rec.Code != 200 || owner.calls() != 1 {
		t.Errorf("got %d, owner calls %d", rec.Code, owner.calls())
	}
}

func TestSlowAnswerWithinTheHoldSucceeds(t *testing.T) {
	central := startPeer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		answering(http.StatusOK)(w, r)
	})
	owner := startPeer(t, answering(200))
	h := forwardingAPI(t, &fakeStore{}, central.url, owner.url)
	rec := send(h, "POST", slowPath, updateBody)
	if rec.Code != http.StatusOK || rec.Body.String() != peerAnswers || owner.calls() != 0 {
		t.Errorf("got %d %s, owner calls %d", rec.Code, rec.Body.String(), owner.calls())
	}
}

func TestSilentPeerGives504AtTheCap(t *testing.T) {
	const limit = 600 * time.Millisecond
	central, owner := hangingPeer(t), startPeer(t, answering(200))
	h := forwardingAPI(t, &fakeStore{}, central.url, owner.url, func(cfg *config.Config) {
		cfg.RequestTimeout = limit
	})
	started := time.Now()
	rec := send(h, "POST", slowPath, updateBody)
	elapsed := time.Since(started)
	if rec.Code != http.StatusGatewayTimeout || owner.calls() != 0 {
		t.Errorf("got %d, owner calls %d", rec.Code, owner.calls())
	}
	if elapsed < limit || elapsed > 2*limit {
		t.Errorf("answered after %v, want about %v", elapsed, limit)
	}
}

func TestRefusedConnectionFallsBackWithinThePeerTimeout(t *testing.T) {
	owner := startPeer(t, answering(200))
	h := forwardingAPI(t, &fakeStore{}, deadURL(), owner.url)
	started := time.Now()
	rec := send(h, "POST", slowPath, updateBody)
	elapsed := time.Since(started)
	if rec.Code != http.StatusOK || owner.calls() != 1 || elapsed >= peerTimeout {
		t.Errorf("got %d, owner calls %d, after %v", rec.Code, owner.calls(), elapsed)
	}
}

func TestForwardedRequestRunsLocally(t *testing.T) {
	central, owner := startPeer(t, answering(200)), startPeer(t, answering(200))
	store := &fakeStore{trip: sampleTrip()}
	h := forwardingAPI(t, store, central.url, owner.url)
	req := httptest.NewRequest("POST", updatePath, strings.NewReader(updateBody))
	req.Header.Set(forwardedHeader, config.RoleFrag3)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || store.calls != 1 || central.calls() != 0 || owner.calls() != 0 {
		t.Errorf("got %d, store %d central %d", rec.Code, store.calls, central.calls())
	}
}

func TestInsertForwardsOnlyForAnotherNodesMonth(t *testing.T) {
	central := startPeer(t, answering(http.StatusCreated))
	store := &fakeStore{trip: sampleTrip()}
	h := forwardingAPI(t, store, central.url, deadURL())
	send(h, "POST", "/api/trips", validInsert)
	if store.calls != 1 || central.calls() != 0 {
		t.Fatalf("month 3: store %d central %d", store.calls, central.calls())
	}
	july := strings.Replace(validInsert, "2025-03-01", "2025-07-01", 1)
	rec := send(h, "POST", "/api/trips", july)
	if rec.Code != http.StatusCreated || store.calls != 1 || central.calls() != 1 {
		t.Fatalf("month 7: got %d, store %d central %d", rec.Code, store.calls, central.calls())
	}
	if central.bodies[0] != july {
		t.Errorf("forwarded body %q", central.bodies[0])
	}
}

func TestRealLocalRowIsNotForwarded(t *testing.T) {
	d := testdb.Open(t, dbTestSchema)
	testdb.SeedTrip(t, d, dbTripID)
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	central := startPeer(t, answering(200))
	cfg := config.Config{
		Role: config.RoleFrag2, DefaultIsolation: "RC", PeerCentralURL: central.url,
	}
	h := New(cfg, d, tmpl, nil).Handler()
	if rec := send(h, "POST", tripURL(dbTripID, "read"), ""); rec.Code != 200 || central.calls() != 0 {
		t.Errorf("local row: got %d, central calls %d", rec.Code, central.calls())
	}
	send(h, "POST", tripURL(missingTrip, "read"), "")
	if central.calls() != 1 {
		t.Errorf("missing row: central calls %d", central.calls())
	}
}
