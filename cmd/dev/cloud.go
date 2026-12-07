package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
)

const (
	cloudUsage = "usage: go run ./cmd/dev cloud " +
		"status|push-env|pull|up|load|check|tunnel|logs ROLE|redeploy|reset|" +
		"stop-node ROLE|start-node ROLE|real-demo ROLE"
	remoteRepo   = "stadvdb-mco2"
	remoteEnvDir = "deploy/cloud-env"
	tunnelPort   = 8081
	nodePort     = 8080
	confirmWord  = "yes"
)

type execFunc func(out io.Writer, name string, args ...string) error

type cloudRunner struct {
	hosts []cloudHost
	exec  execFunc
	in    io.Reader
	out   io.Writer
}

type hostStep func(host cloudHost, out io.Writer) error

func systemExec(out io.Writer, name string, args ...string) error {
	command := exec.Command(name, args...)
	command.Stdout, command.Stderr = out, out
	return command.Run()
}

func sshArgs(host cloudHost, remote string) []string {
	return []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=30", host.Alias, remote}
}

func followArgs(host cloudHost, remote string) []string {
	args := sshArgs(host, remote)
	args[0] = "-tt"
	return args
}

func envPath(role string) string {
	return remoteEnvDir + "/" + role + ".env"
}

func scpArgs(host cloudHost) []string {
	local := envPath(host.Role)
	return []string{"-q", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		local, host.Alias + ":" + remoteRepo + "/" + local}
}

func tunnelArgs(hosts []cloudHost) []string {
	return tunnelArgsFrom(hosts, tunnelPort)
}

func tunnelArgsFrom(hosts []cloudHost, firstPort int) []string {
	args := []string{"-N", "-T", "-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=30"}
	for index, host := range hosts {
		args = append(args, "-L",
			fmt.Sprintf("127.0.0.1:%d:%s:%d", firstPort+index, host.Address, nodePort))
	}
	return append(args, hosts[0].Alias)
}

func inRepo(command string) string {
	return "cd ~/" + remoteRepo + " && " + command
}

func compose(role, action string) string {
	return inRepo("docker compose -f deploy/docker-compose.node.yml --env-file " +
		envPath(role) + " " + action)
}

func statusCommand(string) string {
	return "docker ps --filter label=com.docker.compose.project=mco2-node " +
		"--format '{{.Names}}  {{.Status}}' && " +
		fmt.Sprintf("wget -qO- -T 10 -t 1 http://localhost:%d/api/status", nodePort)
}

func pullCommand(string) string { return inRepo("git pull --ff-only") }

func upCommand(role string) string { return compose(role, "up -d --build --wait") }

func loadCommand(role string) string { return compose(role, "run --rm --build -T loadsample") }

func downCommand(role string) string { return compose(role, "down -v") }

func logsCommand(role string) string { return compose(role, "logs --no-color -f --tail 100 node") }

func checkCommand(role string) string {
	return inRepo(`docker run --rm --network mco2-node_default -v "$PWD":/src:ro -w /src ` +
		"golang:1.26-alpine go run ./cmd/dev cloudcheck " + envPath(role))
}

func prepareEnvCommand(role string) string {
	file := envPath(role)
	return inRepo(fmt.Sprintf("umask 077 && mkdir -p %s && touch %s && chmod 600 %s",
		remoteEnvDir, file, file))
}

type prefixWriter struct {
	prefix  string
	out     io.Writer
	lock    *sync.Mutex
	pending []byte
}

func (writer *prefixWriter) Write(data []byte) (int, error) {
	writer.pending = append(writer.pending, data...)
	for {
		end := bytes.IndexByte(writer.pending, '\n')
		if end < 0 {
			return len(data), nil
		}
		writer.emit(writer.pending[:end])
		writer.pending = writer.pending[end+1:]
	}
}

func (writer *prefixWriter) flush() {
	if len(writer.pending) > 0 {
		writer.emit(writer.pending)
		writer.pending = nil
	}
}

func (writer *prefixWriter) emit(line []byte) {
	writer.lock.Lock()
	defer writer.lock.Unlock()
	fmt.Fprintf(writer.out, "[%s] %s\n", writer.prefix, bytes.TrimRight(line, "\r"))
}

func (cloud cloudRunner) parallel(name string, hosts []cloudHost, step hostStep) error {
	var lock sync.Mutex
	var group sync.WaitGroup
	failures := make([]error, len(hosts))
	for index, host := range hosts {
		group.Add(1)
		go func() {
			defer group.Done()
			writer := &prefixWriter{prefix: host.label(), out: cloud.out, lock: &lock}
			err := step(host, writer)
			writer.flush()
			if err != nil {
				failures[index] = fmt.Errorf("%s failed on %s: %w", name, host.label(), err)
			}
		}()
	}
	group.Wait()
	return errors.Join(failures...)
}

func (cloud cloudRunner) remote(command func(role string) string) hostStep {
	return func(host cloudHost, out io.Writer) error {
		return cloud.exec(out, "ssh", sshArgs(host, command(host.Role))...)
	}
}

func (cloud cloudRunner) onAll(name string, command func(role string) string) func() error {
	return func() error {
		fmt.Fprintf(cloud.out, "== %s\n", name)
		return cloud.parallel(name, cloud.hosts, cloud.remote(command))
	}
}

func inOrder(steps ...func() error) error {
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func (cloud cloudRunner) pushEnv() error {
	for _, host := range cloud.hosts {
		if _, err := os.Stat(envPath(host.Role)); err != nil {
			return fmt.Errorf("%w (ask a teammate for the env files)", err)
		}
	}
	return cloud.parallel("push-env", cloud.hosts, func(host cloudHost, out io.Writer) error {
		prepare := cloud.remote(prepareEnvCommand)
		if err := prepare(host, out); err != nil {
			return err
		}
		if err := cloud.exec(out, "scp", scpArgs(host)...); err != nil {
			return err
		}
		if err := prepare(host, out); err != nil {
			return err
		}
		fmt.Fprintf(out, "copied %s (mode 600)\n", envPath(host.Role))
		return nil
	})
}

func (cloud cloudRunner) confirmReset() error {
	fmt.Fprintf(cloud.out, "reset DELETES the database on all three VMs. Type %q to continue: ",
		confirmWord)
	answer, _ := bufio.NewReader(cloud.in).ReadString('\n')
	if strings.TrimSpace(answer) != confirmWord {
		return errors.New("reset cancelled, nothing was changed")
	}
	return nil
}

func (cloud cloudRunner) logs(role string) error {
	index := slices.IndexFunc(cloud.hosts, func(host cloudHost) bool { return host.Role == role })
	if index < 0 {
		return fmt.Errorf("unknown role %q (want %s)", role, strings.Join(cloudRoles, ", "))
	}
	follow := func(host cloudHost, out io.Writer) error {
		return cloud.exec(out, "ssh", followArgs(host, logsCommand(host.Role))...)
	}
	return cloud.parallel("logs", cloud.hosts[index:index+1], follow)
}

func (cloud cloudRunner) tunnel() error {
	for index, host := range cloud.hosts {
		fmt.Fprintf(cloud.out, "%-8s http://localhost:%d\n", host.Role, tunnelPort+index)
	}
	fmt.Fprintln(cloud.out, "tunnel is open while this runs. Press Ctrl+C to close it.")
	return cloud.exec(cloud.out, "ssh", tunnelArgs(cloud.hosts)...)
}

func (cloud cloudRunner) commands() map[string]func() error {
	pull := cloud.onAll("pull", pullCommand)
	up := cloud.onAll("up", upCommand)
	load := cloud.onAll("load", loadCommand)
	check := cloud.onAll("check", checkCommand)
	return map[string]func() error{
		"status":   cloud.onAll("status", statusCommand),
		"push-env": cloud.pushEnv,
		"pull":     pull,
		"up":       func() error { return inOrder(pull, up) },
		"load":     load,
		"check":    check,
		"tunnel":   cloud.tunnel,
		"redeploy": func() error { return inOrder(pull, up, check) },
		"reset": func() error {
			return inOrder(cloud.confirmReset, cloud.onAll("down", downCommand), up, load)
		},
	}
}

func (cloud cloudRunner) run(args []string) error {
	if len(args) == 2 && args[0] == "logs" {
		return cloud.logs(args[1])
	}
	if len(args) > 0 && slices.Contains(nodeCommands, args[0]) {
		return cloud.nodeCommand(args)
	}
	if len(args) == 1 {
		if command, found := cloud.commands()[args[0]]; found {
			return command()
		}
	}
	return errors.New(cloudUsage)
}

func cloud(args []string) bool {
	hosts, err := loadHosts(hostsFile)
	if err == nil {
		runner := cloudRunner{hosts: hosts, exec: systemExec, in: os.Stdin, out: os.Stdout}
		err = runner.run(args)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAILED\n%v\n", err)
		return false
	}
	return true
}
