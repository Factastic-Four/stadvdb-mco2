// Command dev holds the helper commands that work the same on Linux, macOS and
// Windows (so nobody needs make):
//
//	go run ./cmd/dev setup   create .env, start the 3 nodes, load the sample if present,
//	                         print row counts
//	go run ./cmd/dev nuke    the pre-flight checklist: runs exactly what CI runs
//	go run ./cmd/dev cloud   manage the three cloud VMs over ssh (see docs/CLOUD-OPS.md)
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"stadvdb-mco2/internal/envfile"
)

const (
	composeFile = "deploy/docker-compose.yml"
	usage       = "usage: go run ./cmd/dev setup|nuke|stats|demo|verify|cloudcheck [ENV_FILE]|cloud COMMAND"
)

var maxExtraArguments = map[string]int{"cloudcheck": 1, "cloud": 2}

const skipLoadSampleFormat = "  skip Load sample: %s not found " +
	"(see data/README.md, then run `go run ./cmd/loadsample`)\n"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	commands := map[string]func(extra []string) bool{
		"setup":      func([]string) bool { return setup() },
		"nuke":       func([]string) bool { return nuke() },
		"stats":      func([]string) bool { return stats() },
		"demo":       func([]string) bool { return demo() },
		"verify":     func([]string) bool { return verify() },
		"cloudcheck": cloudcheck,
		"cloud":      cloud,
	}
	command, found := commands[args[0]]
	if !found {
		fmt.Fprintf(os.Stderr, "unknown command %q (want setup, nuke, stats, demo, verify, cloudcheck or cloud)\n",
			args[0])
		return 2
	}
	if len(args)-1 > maxExtraArguments[args[0]] {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if !command(args[1:]) {
		return 1
	}
	return 0
}

// nuke runs the same checks as .github/workflows/ci.yml.
func nuke() bool {
	fmt.Println("MCO2 preflight: the same checks CI runs")
	steps := []struct {
		label string
		args  []string
	}{
		{"Format", []string{"gofmt", "-l", "."}},
		{"Vet", []string{"go", "vet", "./..."}},
		{"Build", []string{"go", "build", "./..."}},
		{"Tests", []string{"go", "test", "./..."}},
	}
	for _, step := range steps {
		output, err := runStep(step.label, nil, step.args...)
		// gofmt -l exits 0 and lists unformatted files; any output is a failure.
		if err == nil && step.label == "Format" && strings.TrimSpace(output) != "" {
			fmt.Printf("  FAILED Format: run `gofmt -w .` (or `make fmt`). Unformatted files:\n%s", output)
			return false
		}
		if err != nil {
			fmt.Printf("  FAILED %s (%s)\n%s\n", step.label, strings.Join(step.args, " "), output)
			return false
		}
	}
	fmt.Println("Preflight OK")
	return true
}

func setup() bool {
	fmt.Println("MCO2 setup")
	if _, err := os.Stat(".env"); os.IsNotExist(err) {
		example, readErr := os.ReadFile(".env.example")
		if readErr != nil || os.WriteFile(".env", example, 0o644) != nil {
			fmt.Println("  FAILED to create .env from .env.example")
			return false
		}
		fmt.Println("  ok   created .env from .env.example")
	} else {
		fmt.Println("  ok   .env already exists")
	}
	env := envfile.Load(".env")

	for _, step := range []struct {
		label string
		args  []string
	}{
		{"Docker is running", []string{"docker", "info"}},
		{"Start 3 MySQL + 3 nodes (first start takes a minute or two)",
			[]string{"docker", "compose", "-f", composeFile, "up", "-d", "--build", "--wait"}},
	} {
		if output, err := runStep(step.label, env, step.args...); err != nil {
			fmt.Printf("  FAILED %s\n%s\n", step.label, output)
			return false
		}
	}

	csvPath := envfile.Value(env, "SAMPLE_CSV", "data/sample.csv")
	if _, err := os.Stat(csvPath); err != nil {
		fmt.Printf(skipLoadSampleFormat, csvPath)
	} else if output, err := runStep("Load sample", env, "go", "run", "./cmd/loadsample"); err != nil {
		fmt.Printf("  FAILED Load sample\n%s\n", output)
		return false
	} else {
		fmt.Print(output)
	}

	for _, node := range []struct{ name, url string }{
		{"central", envfile.Value(env, "CENTRAL_URL", "")},
		{"frag2", envfile.Value(env, "FRAG2_URL", "")},
		{"frag3", envfile.Value(env, "FRAG3_URL", "")},
	} {
		if node.url == "" {
			fmt.Printf("  FAILED %s: set %s_URL in .env\n", node.name, strings.ToUpper(node.name))
			return false
		}
		rows, err := rowCount(node.url)
		if err != nil {
			fmt.Printf("  FAILED %s status: %v\n", node.name, err)
			return false
		}
		fmt.Printf("  %-8s %s rows=%d\n", node.name, node.url, rows)
	}
	fmt.Println("Setup OK")
	return true
}

// runStep runs a command, prints "ok <label> (time)" on success, and returns the combined output.
func runStep(label string, env []string, args ...string) (string, error) {
	started := time.Now()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), env...)
	var buffer bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buffer, &buffer
	err := cmd.Run()
	if err == nil {
		fmt.Printf("  ok   %s (%.1fs)\n", label, time.Since(started).Seconds())
	}
	return buffer.String(), err
}

func rowCount(baseURL string) (int64, error) {
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(baseURL + "/api/status")
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	var status struct {
		RowCount int64 `json:"row_count"`
	}
	return status.RowCount, json.NewDecoder(response.Body).Decode(&status)
}
