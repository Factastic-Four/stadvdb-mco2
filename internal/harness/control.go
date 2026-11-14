package harness

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	CrashFlag     = "flag"
	CrashDocker   = "docker"
	dockerTimeout = 60 * time.Second
)

var containerKeys = map[string]string{
	"central": "CONTAINER_CENTRAL",
	"frag2":   "CONTAINER_FRAG2",
	"frag3":   "CONTAINER_FRAG3",
}

type Controller interface {
	Down(ctx context.Context, role string) error
	Up(ctx context.Context, role string) error
}

type AdminFlag struct {
	Client *Client
	URL    func(role string) (string, error)
}

func (a AdminFlag) Down(ctx context.Context, role string) error {
	nodeURL, err := a.URL(role)
	if err != nil {
		return err
	}
	return a.Client.AdminDown(ctx, nodeURL).Err()
}

func (a AdminFlag) Up(ctx context.Context, role string) error {
	nodeURL, err := a.URL(role)
	if err != nil {
		return err
	}
	return a.Client.AdminUp(ctx, nodeURL).Err()
}

type Docker struct {
	Containers map[string]string
	Run        func(ctx context.Context, args ...string) error
}

func (d Docker) Down(ctx context.Context, role string) error {
	return d.run(ctx, "stop", role)
}

func (d Docker) Up(ctx context.Context, role string) error {
	return d.run(ctx, "start", role)
}

func (d Docker) run(ctx context.Context, verb, role string) error {
	name := d.Containers[role]
	if name == "" {
		return fmt.Errorf("no container name for %s", role)
	}
	return d.Run(ctx, verb, name)
}

func runDocker(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, dockerTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err,
			strings.TrimSpace(string(output)))
	}
	return nil
}

func ParseCrashMode(text string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(text))
	switch mode {
	case "":
		return CrashFlag, nil
	case CrashFlag, CrashDocker:
		return mode, nil
	}
	return "", fmt.Errorf("CRASH_MODE must be flag or docker, got %q", text)
}

func dockerContainers(getenv func(string) string) (map[string]string, error) {
	containers := map[string]string{}
	var missing []string
	for _, role := range Roles {
		key := containerKeys[role]
		containers[role] = getenv(key)
		if containers[role] == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("CRASH_MODE=docker needs these variables: %s",
			strings.Join(missing, ", "))
	}
	return containers, nil
}

func NewController(mode string, env Env, getenv func(string) string) (Controller, error) {
	mode, err := ParseCrashMode(mode)
	if err != nil {
		return nil, err
	}
	if mode == CrashFlag {
		return AdminFlag{Client: env.Client, URL: env.URL}, nil
	}
	containers, err := dockerContainers(getenv)
	if err != nil {
		return nil, err
	}
	return Docker{Containers: containers, Run: runDocker}, nil
}
