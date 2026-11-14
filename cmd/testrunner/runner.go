package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"stadvdb-mco2/internal/envfile"
)

func applyOutcome(result *Result, err error) {
	switch {
	case err == nil:
		result.Outcome = "PASS"
	case errors.Is(err, errNotImplemented):
		result.Outcome, result.Detail = "NOT_IMPLEMENTED", "not implemented"
	default:
		result.Outcome, result.Detail = "FAIL", err.Error()
	}
}

func runCase(ctx context.Context, c Case, run int, env Env) Result {
	rec := newRecorder()
	result := Result{
		CaseID: c.ID, Kind: c.Kind, Name: c.Name, Isolation: c.Isolation,
		Run: run, Started: time.Now(),
	}
	err := c.Run(ctx, env, rec)
	elapsed := time.Since(result.Started)
	result.Duration = elapsed.String()
	result.DurationMS = elapsed.Milliseconds()
	applyOutcome(&result, err)
	rec.apply(&result)
	return result
}

func executeAll(ctx context.Context, chosen []Case, runs int, env Env, out io.Writer) []Result {
	var results []Result
	for _, c := range chosen {
		for run := 1; run <= runs && ctx.Err() == nil; run++ {
			result := runCase(ctx, c, run, env)
			fmt.Fprintln(out, logLine(result))
			results = append(results, result)
		}
	}
	return results
}

func run(args []string, stdout, stderr io.Writer) int {
	settings := envfile.Settings()
	opts, err := parseOptions(args, settings, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	chosen, err := selectCases(cases(), opts.only)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	getenv := func(key string) string { return envfile.Lookup(settings, key, "") }
	env, err := newEnv(opts, getenv("CLUSTER_SECRET"), getenv)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if err := execute(opts, chosen, env, stdout); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func execute(opts options, chosen []Case, env Env, stdout io.Writer) error {
	if err := os.MkdirAll(opts.outDir, 0o755); err != nil {
		return err
	}
	stamp := time.Now().Format("20060102-150405")
	logFile, err := os.Create(filepath.Join(opts.outDir, stamp+".log"))
	if err != nil {
		return err
	}
	defer logFile.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	results := executeAll(ctx, chosen, opts.runs, env, io.MultiWriter(stdout, logFile))
	if err := writeOutputs(opts.outDir, stamp, results); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s/%s.{log,json,csv}\n", opts.outDir, stamp)
	return nil
}
