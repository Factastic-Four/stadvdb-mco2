package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/harness"
	"stadvdb-mco2/internal/status"
)

const (
	demoTimeout    = 5 * time.Second
	countWait      = 60 * time.Second
	countPollEvery = 250 * time.Millisecond
)

type demoNode struct {
	name   string
	urlKey string
}

type nodeReport struct {
	name   string
	url    string
	status status.Status
	err    error
}

var demoNodes = []demoNode{
	{centralName, "CENTRAL_URL"},
	{"frag2", "FRAG2_URL"},
	{"frag3", "FRAG3_URL"},
}

func fetchStatus(baseURL string) (status.Status, error) {
	var result status.Status
	if baseURL == "" {
		return result, errors.New("URL is not set")
	}
	client := http.Client{Timeout: demoTimeout}
	response, err := client.Get(baseURL + "/api/status")
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("status answered %d", response.StatusCode)
	}
	return result, json.NewDecoder(response.Body).Decode(&result)
}

func knownStatus(baseURL string, wait time.Duration) (status.Status, error) {
	var result status.Status
	var err error
	waitErr := harness.WaitUntil(context.Background(), func() (bool, error) {
		result, err = fetchStatus(baseURL)
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return false, err
		}
		return err != nil || !result.Up || result.CountKnown(), nil
	}, countPollEvery, wait)
	if errors.Is(waitErr, harness.ErrTimeout) {
		if err != nil {
			err = fmt.Errorf("row count unavailable: %w", err)
		}
		return result, err
	}
	return result, errors.Join(waitErr, err)
}

func collectReports(settings []string) []nodeReport {
	reports := make([]nodeReport, 0, len(demoNodes))
	for _, node := range demoNodes {
		baseURL := envfile.Lookup(settings, node.urlKey, "")
		result, err := knownStatus(baseURL, countWait)
		reports = append(reports, nodeReport{node.name, baseURL, result, err})
	}
	return reports
}

func nodeLine(report nodeReport) (string, bool) {
	result := report.status
	switch {
	case report.err != nil:
		return fmt.Sprintf("  FAILED %s unreachable: %v", report.name, report.err), false
	case !result.Up:
		return fmt.Sprintf("  FAILED %s is DOWN (simulated crash): press Recover", report.name), false
	case !result.DBOK:
		return fmt.Sprintf("  FAILED row count unavailable on %s: database error: %s",
			report.name, result.Error), false
	case !result.CountKnown():
		return fmt.Sprintf("  FAILED row count unavailable on %s: %s", report.name, result.Error), false
	case result.PendingOutbox > 0:
		return fmt.Sprintf("  FAILED %s has %d pending outbox entries: wait until it is 0",
			report.name, result.PendingOutbox), false
	}
	return fmt.Sprintf("  ok     %s UP, rows=%d, outbox=0", report.name, result.RowCount), true
}

func rowsLine(reports []nodeReport) (string, bool) {
	central, first, second := reports[0].status.RowCount, reports[1].status.RowCount,
		reports[2].status.RowCount
	if central != first+second {
		return fmt.Sprintf("  FAILED rows: central=%d but frag2+frag3=%d", central, first+second), false
	}
	return fmt.Sprintf("  ok     rows: frag2 %d + frag3 %d = central %d", first, second, central), true
}

func isolationLine(defaultIsolation string) string {
	if defaultIsolation == "" {
		return "  info   no default isolation set: choose a level in the page before each action"
	}
	return fmt.Sprintf("  ok     default isolation: %s", defaultIsolation)
}

func evaluateDemo(reports []nodeReport) ([]string, bool) {
	lines := []string{}
	allOk := true
	for _, report := range reports {
		line, ok := nodeLine(report)
		lines = append(lines, line)
		allOk = allOk && ok
	}
	if !allOk {
		return lines, false
	}
	line, ok := rowsLine(reports)
	lines = append(lines, line, isolationLine(reports[0].status.DefaultIsolation))
	return lines, ok
}

func printDemoUrls(reports []nodeReport) {
	fmt.Println("Open these in three browser windows:")
	for _, report := range reports {
		fmt.Printf("  %-8s %s\n", report.name, report.url)
	}
	fmt.Printf("  cluster  %s/cluster\n", reports[0].url)
	fmt.Println("Add ?present=1 to any page for the projector size.")
}

func demo() bool {
	fmt.Println("MCO2 demo preflight")
	reports := collectReports(envfile.Settings())
	lines, ok := evaluateDemo(reports)
	for _, line := range lines {
		fmt.Println(line)
	}
	if !ok {
		fmt.Println("Not ready: fix the lines marked FAILED, then run again")
		return false
	}
	printDemoUrls(reports)
	fmt.Println("Demo ready")
	return true
}
