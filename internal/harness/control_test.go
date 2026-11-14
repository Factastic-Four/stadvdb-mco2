package harness

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseCrashMode(t *testing.T) {
	good := map[string]string{"": "flag", "flag": "flag", " DOCKER ": "docker", "Flag": "flag"}
	for text, want := range good {
		if got, err := ParseCrashMode(text); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"kill", "docker compose", "1"} {
		if _, err := ParseCrashMode(text); err == nil || !strings.Contains(err.Error(), "CRASH_MODE") {
			t.Errorf("%q should be rejected with a clear message, got %v", text, err)
		}
	}
}

func TestNewControllerChoosesByMode(t *testing.T) {
	env := Env{Client: newTestClient()}
	noEnv := func(string) string { return "" }
	if controller, err := NewController("", env, noEnv); err != nil {
		t.Fatal(err)
	} else if _, isFlag := controller.(AdminFlag); !isFlag {
		t.Errorf("the default should be the admin flag, got %T", controller)
	}
	names := map[string]string{
		"CONTAINER_CENTRAL": "c1", "CONTAINER_FRAG2": "c2", "CONTAINER_FRAG3": "c3",
	}
	controller, err := NewController("docker", env, func(key string) string { return names[key] })
	docker, isDocker := controller.(Docker)
	if err != nil || !isDocker || docker.Containers["frag2"] != "c2" {
		t.Errorf("got %T %+v, %v", controller, controller, err)
	}
	if _, err := NewController("explode", env, noEnv); err == nil {
		t.Error("a bad mode should fail")
	}
}

func TestDockerModeNeedsAllContainerNames(t *testing.T) {
	getenv := func(key string) string {
		if key == "CONTAINER_CENTRAL" {
			return "c1"
		}
		return ""
	}
	_, err := NewController("docker", Env{}, getenv)
	if err == nil || !strings.Contains(err.Error(), "CONTAINER_FRAG2, CONTAINER_FRAG3") ||
		strings.Contains(err.Error(), "CONTAINER_CENTRAL") {
		t.Errorf("got %v", err)
	}
}

func TestDockerRunsStopAndStartOnTheRightContainer(t *testing.T) {
	var calls [][]string
	docker := Docker{
		Containers: map[string]string{"frag2": "node-frag2-1"},
		Run: func(ctx context.Context, args ...string) error {
			calls = append(calls, args)
			return nil
		},
	}
	if err := docker.Down(context.Background(), "frag2"); err != nil {
		t.Fatal(err)
	}
	if err := docker.Up(context.Background(), "frag2"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || strings.Join(calls[0], " ") != "stop node-frag2-1" ||
		strings.Join(calls[1], " ") != "start node-frag2-1" {
		t.Errorf("got %v", calls)
	}
	if err := docker.Down(context.Background(), "frag3"); err == nil {
		t.Error("a role without a container should fail")
	}
}

func TestDockerPassesOnTheCommandError(t *testing.T) {
	boom := errors.New("docker exploded")
	docker := Docker{
		Containers: map[string]string{"central": "c"},
		Run:        func(context.Context, ...string) error { return boom },
	}
	if err := docker.Up(context.Background(), "central"); !errors.Is(err, boom) {
		t.Errorf("got %v", err)
	}
}

func TestAdminFlagCallsTheAdminEndpoints(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Write([]byte(`{"down":true}`))
	}))
	defer server.Close()
	env := Env{Frag2URL: server.URL, Client: NewClient("s", time.Second)}
	controller := AdminFlag{Client: env.Client, URL: env.URL}
	if err := controller.Down(context.Background(), "frag2"); err != nil {
		t.Fatal(err)
	}
	if err := controller.Up(context.Background(), "frag2"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, ",") != "POST /admin/down,POST /admin/up" {
		t.Errorf("got %v", paths)
	}
	if err := controller.Down(context.Background(), "mars"); err == nil {
		t.Error("an unknown role should fail")
	}
}

func TestAdminFlagReportsAnErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"missing or wrong cluster secret"}`, http.StatusUnauthorized)
	}))
	defer server.Close()
	env := Env{CentralURL: server.URL, Client: newTestClient()}
	err := AdminFlag{Client: env.Client, URL: env.URL}.Down(context.Background(), "central")
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("got %v", err)
	}
}
