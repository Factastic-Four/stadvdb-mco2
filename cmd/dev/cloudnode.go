package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"stadvdb-mco2/internal/api"
	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/harness"
)

const (
	nodeContainer = "mco2-node-node-1"

	// These ports differ from `cloud tunnel`, so both can be open at once.
	demoTunnelPort  = 18081
	tunnelWait      = 20 * time.Second
	drainWait       = 60 * time.Second
	drainPollEvery  = 500 * time.Millisecond
	tripCallTimeout = 35 * time.Second
	defaultDemoTrip = 5

	nodeUsage = "usage: go run ./cmd/dev cloud stop-node|start-node|real-demo " +
		"frag2|frag3|central [--dry-run] [--allow-central] [--trip ID (real-demo only)]"
)

var nodeCommands = []string{"stop-node", "start-node", "real-demo"}

type nodeAction struct {
	cloudRunner
	target cloudHost
	dryRun bool
	urls   []string // One URL per host, in the order of cloud.hosts.
}

func (cloud cloudRunner) nodeCommand(args []string) error {
	name := args[0]
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dryRun := flags.Bool("dry-run", false, "print the commands and change nothing")
	allowCentral := flags.Bool("allow-central", false, "allow ROLE central")
	trip := int64(defaultDemoTrip)
	if name == "real-demo" {
		flags.Int64Var(&trip, "trip", trip, "trip to update")
	}
	// Flags may come before or after ROLE.
	var roles []string
	for rest := args[1:]; ; rest = flags.Args()[1:] {
		if err := flags.Parse(rest); err != nil {
			return fmt.Errorf("%w\n%s", err, nodeUsage)
		}
		if flags.NArg() == 0 {
			break
		}
		roles = append(roles, flags.Arg(0))
	}
	if len(roles) != 1 {
		return errors.New(nodeUsage)
	}
	target, err := cloud.nodeHost(roles[0], *allowCentral)
	if err != nil {
		return err
	}
	action := nodeAction{cloudRunner: cloud, target: target, dryRun: *dryRun}
	if action.dryRun {
		fmt.Fprintln(action.out, "DRY RUN: nothing is changed")
		action.exec = printCommand
	}
	switch name {
	case "stop-node":
		return action.stop()
	case "start-node":
		return action.withTunnel(action.start)
	}
	return action.withTunnel(func() error { return action.realDemo(trip) })
}

func (cloud cloudRunner) nodeHost(role string, allowCentral bool) (cloudHost, error) {
	if role == config.RoleCentral && !allowCentral {
		return cloudHost{}, errors.New("refusing to stop or start central: " +
			"the cluster page lives on central (add --allow-central to do it anyway)")
	}
	index := slices.IndexFunc(cloud.hosts, func(host cloudHost) bool { return host.Role == role })
	if index < 0 {
		return cloudHost{}, fmt.Errorf("unknown role %q (want frag2, frag3 or central)", role)
	}
	return cloud.hosts[index], nil
}

// printCommand replaces systemExec in a dry run.
func printCommand(out io.Writer, name string, args ...string) error {
	last := len(args) - 1
	quoted := "'" + strings.ReplaceAll(args[last], "'", `'\''`) + "'"
	fmt.Fprintf(out, "%s %s %s\n", name, strings.Join(args[:last], " "), quoted)
	return nil
}

func (action nodeAction) onTarget(name, command string) error {
	return action.parallel(name, []cloudHost{action.target},
		action.remote(func(string) string { return command }))
}

func (action nodeAction) stop() error {
	fmt.Fprintf(action.out, "== stop %s\n", action.target.Role)
	if err := action.onTarget("stop-node", "docker stop "+nodeContainer); err != nil {
		return err
	}
	fmt.Fprintln(action.out, "== restart policy")
	inspect := "docker inspect --format '{{.HostConfig.RestartPolicy.Name}}' " + nodeContainer
	if err := action.onTarget("inspect", inspect); err != nil {
		return err
	}
	fmt.Fprintln(action.out, "== status of the other two nodes")
	others := slices.DeleteFunc(slices.Clone(action.hosts), func(host cloudHost) bool {
		return host.Role == action.target.Role
	})
	return action.parallel("status", others, action.remote(statusCommand))
}

// apiIndex is the node that stays up and takes the update: central, or frag2 if central stops.
// cloud.hosts is ordered by role, so central is 0 and frag2 is 1.
func (action nodeAction) apiIndex() int {
	if action.target.Role == config.RoleCentral {
		return 1
	}
	return 0
}

// withTunnel gives the step HTTP access to all three nodes through central's VM.
// One SSH login per request would be too slow to poll every 500 ms.
func (action *nodeAction) withTunnel(step func() error) error {
	for index := range action.hosts {
		action.urls = append(action.urls, fmt.Sprintf("http://127.0.0.1:%d", demoTunnelPort+index))
	}
	if action.dryRun {
		action.printTunnel()
		return step()
	}
	args := append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"},
		tunnelArgsFrom(action.hosts, demoTunnelPort)...)
	// The output of ssh is dropped because it can show host addresses.
	tunnel := exec.Command("ssh", args...)
	if err := tunnel.Start(); err != nil {
		return err
	}
	closed := make(chan error, 1)
	go func() { closed <- tunnel.Wait() }()
	defer tunnel.Process.Kill()
	err := harness.WaitUntil(context.Background(), func() (bool, error) {
		select {
		case exit := <-closed:
			closed <- exit
			return true, nil
		default:
		}
		_, err := fetchStatus(action.urls[action.apiIndex()])
		return err == nil, err
	}, drainPollEvery, tunnelWait)
	if err != nil || len(closed) > 0 {
		return fmt.Errorf("ssh tunnel did not open: are ports %d to %d free, and does "+
			"`cloud status` work?", demoTunnelPort, demoTunnelPort+len(action.hosts)-1)
	}
	return step()
}

// printTunnel shows the tunnel command without the private addresses.
func (action nodeAction) printTunnel() {
	hidden := slices.Clone(action.hosts)
	for index := range hidden {
		hidden[index].Address = "<" + hidden[index].Role + "-address>"
	}
	fmt.Fprintf(action.out, "ssh %s\n",
		strings.Join(tunnelArgsFrom(hidden, demoTunnelPort), " "))
}

func (action *nodeAction) start() error {
	fmt.Fprintf(action.out, "== start %s\n", action.target.Role)
	if err := action.onTarget("start-node", "docker start "+nodeContainer); err != nil {
		return err
	}
	if action.dryRun {
		fmt.Fprintf(action.out, "then GET /api/status of all three nodes every %s, up to %s\n",
			drainPollEvery, drainWait)
		return nil
	}
	started := time.Now()
	var reports []nodeReport
	err := harness.WaitUntil(context.Background(), func() (bool, error) {
		reports = action.reports()
		return drained(reports), nil
	}, drainPollEvery, drainWait)
	if err != nil {
		for _, report := range reports {
			line, _ := nodeLine(report)
			fmt.Fprintln(action.out, line)
		}
		return fmt.Errorf("the cluster did not drain: %w", err)
	}
	fmt.Fprintf(action.out, "drain time: %.1f s after docker start\n", time.Since(started).Seconds())
	line, equal := rowsLine(reports)
	fmt.Fprintln(action.out, line)
	if !equal {
		return errors.New("row counts differ")
	}
	return nil
}

// reports asks all three nodes at the same time.
func (action *nodeAction) reports() []nodeReport {
	reports := make([]nodeReport, len(action.hosts))
	var group sync.WaitGroup
	for index, host := range action.hosts {
		group.Add(1)
		go func() {
			defer group.Done()
			result, err := fetchStatus(action.urls[index])
			reports[index] = nodeReport{host.Role, action.urls[index], result, err}
		}()
	}
	group.Wait()
	return reports
}

// A node with a database error reports pending_outbox=0, so CountKnown is needed too.
func drained(reports []nodeReport) bool {
	return !slices.ContainsFunc(reports, func(report nodeReport) bool {
		return report.err != nil || !report.status.CountKnown() || report.status.PendingOutbox != 0
	})
}

// tripCall sends the same request as the web page. The page makes you pick a level; we use RC.
func tripCall(baseURL string, trip int64, action, body string) (api.TripJSON, error) {
	var answer struct {
		api.Response
		api.ErrorResponse
	}
	client := http.Client{Timeout: tripCallTimeout}
	url := fmt.Sprintf("%s/api/trips/%d/%s?isolation=RC&hold_ms=0", baseURL, trip, action)
	response, err := client.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		return api.TripJSON{}, err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return api.TripJSON{}, fmt.Errorf("%s trip %d: bad answer: %w", action, trip, err)
	}
	if response.StatusCode != http.StatusOK || answer.Trip == nil {
		return api.TripJSON{}, fmt.Errorf("%s trip %d answered %d: %s",
			action, trip, response.StatusCode, answer.Error)
	}
	return *answer.Trip, nil
}

func (action *nodeAction) realDemo(trip int64) error {
	role := action.target.Role
	central := role == config.RoleCentral
	index := action.apiIndex()
	writer, url := action.hosts[index].Role, action.urls[index]
	owner, restart := role, "go run ./cmd/dev cloud start-node "+role
	if central {
		owner, restart = fragment.Frag2, restart+" --allow-central"
	}
	if action.dryRun {
		fmt.Fprintf(action.out, "POST %s /api/trips/%d/read (check the owner and version)\n",
			writer, trip)
		if err := action.stop(); err != nil {
			return err
		}
		if central {
			fmt.Fprintf(action.out, "GET %s /api/status (pending_outbox before)\n", writer)
		}
		fmt.Fprintf(action.out, "POST %s /api/trips/%d/update?isolation=RC&hold_ms=0 "+
			"{\"fare_amount\": old + 1}\nGET %s /api/status\nwait for Enter\n", writer, trip, writer)
		return action.start()
	}
	// Check the trip first, so a wrong id stops nothing.
	before, err := tripCall(url, trip, "read", "{}")
	if err != nil {
		return err
	}
	months := fragment.MonthsOf(owner)
	if !slices.Contains(months, before.PickupMonth) {
		return fmt.Errorf("trip %d has pickup_month %d, but %s owns months %d to %d: use --trip",
			trip, before.PickupMonth, owner, months[0], months[len(months)-1])
	}
	fmt.Fprintf(action.out, "trip %d before: version %d, fare_amount %.2f\n",
		trip, before.Version, before.FareAmount)
	err = action.stop()
	if err == nil && central {
		err = action.printOutbox(" before the update")
	}
	if err == nil {
		err = action.updateWhileDown(before)
	}
	if err != nil {
		return fmt.Errorf("%w\n%s may still be stopped, start it with: %s", err, role, restart)
	}
	if err := action.start(); err != nil {
		return err
	}
	readers := []int{index, slices.Index(action.hosts, action.target)}
	if central {
		readers = []int{index}
	}
	for _, reader := range readers {
		after, err := tripCall(action.urls[reader], trip, "read", "{}")
		if err != nil {
			return err
		}
		fmt.Fprintf(action.out, "trip %d on %s: version %d, fare_amount %.2f\n",
			trip, action.hosts[reader].Role, after.Version, after.FareAmount)
	}
	return nil
}

func (action *nodeAction) printOutbox(when string) error {
	index := action.apiIndex()
	writer := action.hosts[index].Role
	result, err := fetchStatus(action.urls[index])
	if err != nil {
		return err
	}
	if !result.CountKnown() {
		return fmt.Errorf("%s cannot report its outbox: %s", writer, result.Error)
	}
	fmt.Fprintf(action.out, "%s pending_outbox%s: %d\n", writer, when, result.PendingOutbox)
	return nil
}

func (action *nodeAction) updateWhileDown(before api.TripJSON) error {
	index := action.apiIndex()
	fare := math.Round((before.FareAmount+1)*100) / 100
	after, err := tripCall(action.urls[index], before.TripID, "update",
		fmt.Sprintf(`{"fare_amount": %g}`, fare))
	if err != nil {
		return err
	}
	fmt.Fprintf(action.out, "== update on %s\ntrip %d version %d -> %d, fare_amount %.2f\n",
		action.hosts[index].Role, before.TripID, before.Version, after.Version, after.FareAmount)
	when := ""
	if action.target.Role == config.RoleCentral {
		when = " after the update"
	}
	if err := action.printOutbox(when); err != nil {
		return err
	}
	fmt.Fprintf(action.out, "Press Enter to start %s again. ", action.target.Role)
	if _, err := bufio.NewReader(action.in).ReadString('\n'); err != nil {
		return fmt.Errorf("no Enter received: %w", err)
	}
	return nil
}
