package main

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/harness"
)

const defaultTimeout = 30 * time.Second

type options struct {
	central, frag2, frag3 string
	runs                  int
	outDir                string
	only                  string
	crashMode             string
	timeout               time.Duration
}

func parseOptions(args, settings []string, output io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("testrunner", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&opts.central, "central", envfile.Lookup(settings, "CENTRAL_URL", ""),
		"central node URL")
	flags.StringVar(&opts.frag2, "frag2", envfile.Lookup(settings, "FRAG2_URL", ""),
		"frag2 node URL")
	flags.StringVar(&opts.frag3, "frag3", envfile.Lookup(settings, "FRAG3_URL", ""),
		"frag3 node URL")
	flags.IntVar(&opts.runs, "runs", 3, "runs per case")
	flags.StringVar(&opts.outDir, "out", "results", "directory for log files")
	flags.StringVar(&opts.only, "only", "", "comma list of case ids, for example C1-RU,F1")
	flags.StringVar(&opts.crashMode, "crash-mode", envfile.Lookup(settings, "CRASH_MODE", ""),
		"how failure cases stop a node: flag or docker")
	flags.DurationVar(&opts.timeout, "timeout", defaultTimeout, "timeout of every node call")
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	return opts, opts.validate()
}

func (o options) validate() error {
	urls := []struct{ name, value string }{
		{"central", o.central}, {"frag2", o.frag2}, {"frag3", o.frag3},
	}
	for _, entry := range urls {
		if entry.value == "" {
			return fmt.Errorf("no %s URL: set %s_URL in .env or pass -%s", entry.name,
				strings.ToUpper(entry.name), entry.name)
		}
	}
	if o.runs < 1 {
		return fmt.Errorf("-runs must be at least 1, got %d", o.runs)
	}
	if o.timeout <= 0 {
		return fmt.Errorf("-timeout must be positive, got %s", o.timeout)
	}
	_, err := harness.ParseCrashMode(o.crashMode)
	return err
}

func selectCases(all []Case, only string) ([]Case, error) {
	if strings.TrimSpace(only) == "" {
		return all, nil
	}
	wanted := map[string]bool{}
	for _, id := range strings.Split(only, ",") {
		wanted[strings.TrimSpace(id)] = true
	}
	var chosen []Case
	for _, c := range all {
		if wanted[c.ID] {
			chosen = append(chosen, c)
			delete(wanted, c.ID)
		}
	}
	if len(wanted) > 0 {
		return nil, unknownCases(all, wanted)
	}
	return chosen, nil
}

func unknownCases(all []Case, unknown map[string]bool) error {
	var bad, known []string
	for _, c := range all {
		known = append(known, c.ID)
	}
	for id := range unknown {
		bad = append(bad, fmt.Sprintf("%q", id))
	}
	sort.Strings(bad)
	return fmt.Errorf("unknown case id %s: choose from %s",
		strings.Join(bad, ", "), strings.Join(known, ", "))
}

func newEnv(opts options, secret string, getenv func(string) string) (Env, error) {
	env := Env{
		CentralURL: opts.central, Frag2URL: opts.frag2, Frag3URL: opts.frag3,
		Client: harness.NewClient(secret, opts.timeout),
	}
	crash, err := harness.NewController(opts.crashMode, env, getenv)
	if err != nil {
		return env, err
	}
	env.Crash = crash
	return env, nil
}
