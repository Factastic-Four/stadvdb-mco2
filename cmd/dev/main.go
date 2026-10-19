// Command dev holds the helper commands that work the same on Linux, macOS and
// Windows (so nobody needs make):
//
//	go run ./cmd/dev setup   create .env, start the 3 nodes, load the sample if present, print row counts
//	go run ./cmd/dev nuke    the pre-flight checklist: runs exactly what CI runs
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
)

const composeFile = "deploy/docker-compose.yml"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/dev setup|nuke")
		os.Exit(2)
	}
	var ok bool
	switch os.Args[1] {
	case "setup":
		ok = setup()
	case "nuke":
		ok = nuke()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (want setup or nuke)\n", os.Args[1])
		os.Exit(2)
	}
	if !ok {
		os.Exit(1)
	}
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
	env := loadEnvFile(".env")

	for _, step := range []struct {
		label string
		args  []string
	}{
		{"Docker is running", []string{"docker", "info"}},
		{"Start 3 MySQL + 3 nodes (first start takes a minute or two)", []string{"docker", "compose", "-f", composeFile, "up", "-d", "--build", "--wait"}},
	} {
		if output, err := runStep(step.label, env, step.args...); err != nil {
			fmt.Printf("  FAILED %s\n%s\n", step.label, output)
			return false
		}
	}

	csvPath := valueOr(env, "SAMPLE_CSV", "data/sample.csv")
	if _, err := os.Stat(csvPath); err != nil {
		fmt.Printf("  skip Load sample: %s not found (see data/README.md, then run `go run ./cmd/loadsample`)\n", csvPath)
	} else if output, err := runStep("Load sample", env, "go", "run", "./cmd/loadsample"); err != nil {
		fmt.Printf("  FAILED Load sample\n%s\n", output)
		return false
	} else {
		fmt.Print(output)
	}

	for _, node := range []struct{ name, url string }{
		{"central", valueOr(env, "CENTRAL_URL", "http://127.0.0.1:8081")},
		{"frag2", valueOr(env, "FRAG2_URL", "http://127.0.0.1:8082")},
		{"frag3", valueOr(env, "FRAG3_URL", "http://127.0.0.1:8083")},
	} {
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

// loadEnvFile reads KEY=VALUE lines (skipping blanks and # comments) as "KEY=VALUE" strings.
func loadEnvFile(path string) []string {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pairs []string
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && strings.Contains(line, "=") {
			pairs = append(pairs, line)
		}
	}
	return pairs
}

func valueOr(pairs []string, key, fallback string) string {
	for _, pair := range pairs {
		if value, found := strings.CutPrefix(pair, key+"="); found {
			return value
		}
	}
	return fallback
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
