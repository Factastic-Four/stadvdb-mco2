package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

var testHosts = []cloudHost{
	{"s0", "central", "10.0.0.1"}, {"s1", "frag2", "10.0.0.2"}, {"s2", "frag3", "10.0.0.3"},
}

func TestParseHostsOrdersByRole(t *testing.T) {
	hosts, err := parseHosts([]byte(`[
		{"alias": "s2", "role": "frag3", "address": "10.0.0.3"},
		{"alias": "s0", "role": "central", "address": "10.0.0.1"},
		{"alias": "s1", "role": "frag2", "address": "10.0.0.2"}]`))
	if err != nil || !slices.Equal(hosts, testHosts) {
		t.Fatalf("got %+v, %v", hosts, err)
	}
}

func TestParseHostsRejectsBadInput(t *testing.T) {
	good := `[{"alias":"s0","role":"central","address":"a"},
		{"alias":"s1","role":"frag2","address":"b"},{"alias":"s2","role":"frag3","address":"c"}]`
	if _, err := parseHosts([]byte(good)); err != nil {
		t.Fatal(err)
	}
	bad := map[string]string{
		"not json":        "nope",
		"too few":         `[]`,
		"trailing text":   good + "x",
		"unknown field":   strings.Replace(good, `"address":"a"`, `"adress":"a"`, 1),
		"duplicate role":  strings.Replace(good, "frag3", "frag2", 1),
		"duplicate alias": strings.Replace(good, `"s1"`, `"s0"`, 1),
		"option as alias": strings.Replace(good, `"s0"`, `"-oProxyCommand=x"`, 1),
		"space in alias":  strings.Replace(good, `"s0"`, `"s 0"`, 1),
		"empty address":   strings.Replace(good, `"a"`, `""`, 1),
		"placeholder":     strings.Replace(good, `"a"`, `"CHANGE_ME_ip"`, 1),
	}
	for name, content := range bad {
		if _, err := parseHosts([]byte(content)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestExampleHostsNeedEditing(t *testing.T) {
	content, err := os.ReadFile("../../" + hostsExampleFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseHosts(content); err == nil {
		t.Error("the example must be rejected until it is filled in")
	}
	filled := strings.ReplaceAll(string(content), "CHANGE_ME_", "")
	if _, err := parseHosts([]byte(filled)); err != nil {
		t.Errorf("the filled example should parse: %v", err)
	}
}

func TestRemoteCommandIsOneArgument(t *testing.T) {
	args := sshArgs(testHosts[1], upCommand("frag2"))
	want := "cd ~/stadvdb-mco2 && docker compose -f deploy/docker-compose.node.yml " +
		"--env-file deploy/cloud-env/frag2.env up -d --build --wait"
	if args[len(args)-1] != want || args[len(args)-2] != "s1" {
		t.Errorf("got %q", args)
	}
}

func TestOnlyLogsForcesATerminal(t *testing.T) {
	follow := followArgs(testHosts[0], "x")
	if follow[0] != "-tt" || sshArgs(testHosts[0], "x")[0] != "-T" {
		t.Errorf("got %q", follow)
	}
}

func TestScpAndTunnelArgs(t *testing.T) {
	args := scpArgs(testHosts[0])
	want := []string{"deploy/cloud-env/central.env", "s0:stadvdb-mco2/deploy/cloud-env/central.env"}
	if !slices.Equal(args[len(args)-2:], want) {
		t.Errorf("scp got %q", args)
	}
	tunnel := strings.Join(tunnelArgs(testHosts), " ")
	for _, part := range []string{"-L 127.0.0.1:8081:10.0.0.1:8080",
		"-L 127.0.0.1:8082:10.0.0.2:8080", "-L 127.0.0.1:8083:10.0.0.3:8080"} {
		if !strings.Contains(tunnel, part) {
			t.Errorf("tunnel lacks %q: %s", part, tunnel)
		}
	}
	if !strings.HasSuffix(tunnel, " s0") {
		t.Errorf("tunnel must go through s0: %s", tunnel)
	}
}

type fakeSSH struct {
	lock     sync.Mutex
	commands []string
	failOn   string
}

func (fake *fakeSSH) exec(out io.Writer, name string, args ...string) error {
	fake.lock.Lock()
	defer fake.lock.Unlock()
	command := args[len(args)-1]
	fake.commands = append(fake.commands, command)
	io.WriteString(out, "one\r\ntwo")
	if fake.failOn != "" && strings.Contains(command, fake.failOn) &&
		strings.Contains(command, "frag2") {
		return errors.New("exit status 1")
	}
	return nil
}

func (fake *fakeSSH) count(part string) int {
	total := 0
	for _, command := range fake.commands {
		if strings.Contains(command, part) {
			total++
		}
	}
	return total
}

func fakeRunner(fake *fakeSSH, input string, out io.Writer) cloudRunner {
	return cloudRunner{hosts: testHosts, exec: fake.exec, in: strings.NewReader(input), out: out}
}

func TestOutputIsPrefixed(t *testing.T) {
	var out bytes.Buffer
	if err := fakeRunner(&fakeSSH{}, "", &out).run([]string{"pull"}); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"[s0 central] one\n", "[s1 frag2] two\n", "[s2 frag3] one\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %q", line, out.String())
		}
	}
}

func TestFailureStopsLaterSteps(t *testing.T) {
	fake := &fakeSSH{failOn: "up -d"}
	err := fakeRunner(fake, "", io.Discard).run([]string{"redeploy"})
	if err == nil || !strings.Contains(err.Error(), "up failed on s1 frag2") {
		t.Fatalf("got %v", err)
	}
	if fake.count("up -d") != 3 || fake.count("cloudcheck") != 0 {
		t.Errorf("all hosts finish the step, then stop: %q", fake.commands)
	}
}

func TestResetNeedsYes(t *testing.T) {
	for _, input := range []string{"", "y\n", "YES\n", "no\n"} {
		fake := &fakeSSH{}
		err := fakeRunner(fake, input, io.Discard).run([]string{"reset"})
		if err == nil || len(fake.commands) != 0 {
			t.Errorf("%q must change nothing: %v %q", input, err, fake.commands)
		}
	}
	fake := &fakeSSH{}
	if err := fakeRunner(fake, "yes\r\n", io.Discard).run([]string{"reset"}); err != nil {
		t.Fatal(err)
	}
	if fake.count("down -v") != 3 || fake.count("up -d") != 3 || fake.count("loadsample") != 3 {
		t.Errorf("got %q", fake.commands)
	}
}

func TestBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"logs"}, {"logs", "frag9"}, {"up", "x"}} {
		fake := &fakeSSH{}
		if err := fakeRunner(fake, "", io.Discard).run(args); err == nil || len(fake.commands) != 0 {
			t.Errorf("%q should fail without running anything", args)
		}
	}
}
