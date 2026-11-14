package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/peer"
)

const (
	dbPingTimeout   = 5 * time.Second
	secretMinLength = 12
	placeholderMark = "CHANGE_ME"
	publicDevSecret = "dev-cluster-secret"
)

type checkResult struct {
	name   string
	ok     bool
	detail string
	hint   string
}

type pinger func(ctx context.Context, dsn string) error

func pingMySQL(ctx context.Context, dsn string) error {
	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, dbPingTimeout)
	defer cancel()
	return conn.PingContext(ctx)
}

func pass(name, detail string) checkResult {
	return checkResult{name: name, ok: true, detail: detail}
}

func fail(name, detail, hint string) checkResult {
	return checkResult{name: name, detail: detail, hint: hint}
}

func checkSecret(secret string) checkResult {
	const name = "cluster secret"
	switch {
	case secret == "":
		return fail(name, "CLUSTER_SECRET is empty",
			"set a long random value, the same on all three nodes")
	case strings.Contains(secret, placeholderMark) || secret == publicDevSecret:
		return fail(name, "CLUSTER_SECRET is still a placeholder or the public dev value",
			"replace it with your own value, the same on all three nodes")
	case len(secret) < secretMinLength:
		return fail(name, "CLUSTER_SECRET is shorter than 12 characters", "use a longer value")
	}
	return pass(name, "set, not a placeholder")
}

func checkDatabase(ctx context.Context, dsn string, ping pinger) checkResult {
	const name = "local database"
	if dsn == "" {
		return fail(name, "DATABASE_DSN is empty", "set DATABASE_DSN in the node's env file")
	}
	if err := ping(ctx, dsn); err != nil {
		return fail(name, "cannot connect: "+sanitize(err, dsn),
			"is MySQL running on this machine? check the user, password and port in DATABASE_DSN")
	}
	return pass(name, "connected")
}

func sanitize(err error, secrets ...string) string {
	text := err.Error()
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[hidden]")
		}
	}
	return text
}

func peerHint(role, baseURL string, err error) string {
	switch {
	case peer.IsTimeout(err):
		return fmt.Sprintf("no answer in time: check the firewall between the machines (curl %s/healthz)",
			baseURL)
	case peer.IsUnreachable(err):
		return fmt.Sprintf("is the %s node running? is its port open? (curl %s/healthz)", role, baseURL)
	}
	return fmt.Sprintf("the %s node answered with an error: read its log", role)
}

func checkPeer(ctx context.Context, client *peer.Client, role string) checkResult {
	name := "healthz " + role
	baseURL, err := client.URL(role)
	if err != nil {
		return fail(name, err.Error(), fmt.Sprintf("set PEER_%s_URL in the node's env file",
			strings.ToUpper(role)))
	}
	if err := client.Health(ctx, role); err != nil {
		return fail(name, err.Error(), peerHint(role, baseURL, err))
	}
	return pass(name, baseURL+" answered ok")
}

func sourceFor(path string) (func(string) string, error) {
	if path == "" {
		settings := envfile.Settings()
		return func(key string) string { return envfile.Lookup(settings, key, "") }, nil
	}
	pairs := envfile.Load(path)
	if len(pairs) == 0 {
		return nil, fmt.Errorf("env file %s is missing or has no KEY=value lines", path)
	}
	return func(key string) string { return envfile.Value(pairs, key, "") }, nil
}

func peerClientFrom(get func(string) string) (*peer.Client, error) {
	timeout, err := config.ParsePeerTimeout(get("PEER_TIMEOUT_MS"))
	if err != nil {
		return nil, err
	}
	return peer.NewClient(config.Config{
		PeerCentralURL: get("PEER_CENTRAL_URL"), PeerFrag2URL: get("PEER_FRAG2_URL"),
		PeerFrag3URL: get("PEER_FRAG3_URL"), PeerTimeout: timeout,
	}), nil
}

func runChecks(ctx context.Context, get func(string) string, ping pinger) []checkResult {
	client, err := peerClientFrom(get)
	if err != nil {
		return []checkResult{fail("peer timeout", err.Error(), "fix PEER_TIMEOUT_MS")}
	}
	results := []checkResult{
		checkSecret(get("CLUSTER_SECRET")),
		checkDatabase(ctx, get("DATABASE_DSN"), ping),
	}
	for _, role := range []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3} {
		results = append(results, checkPeer(ctx, client, role))
	}
	return results
}

func printChecks(results []checkResult) bool {
	allOk := true
	for _, result := range results {
		if result.ok {
			fmt.Printf("  pass  %-16s %s\n", result.name, result.detail)
			continue
		}
		allOk = false
		fmt.Printf("  FAIL  %-16s %s\n        hint: %s\n", result.name, result.detail, result.hint)
	}
	return allOk
}

func cloudcheck(args []string) bool {
	path := ""
	if len(args) > 0 {
		path = args[0]
	}
	get, err := sourceFor(path)
	if err != nil {
		fmt.Println("  FAIL ", err)
		return false
	}
	fmt.Println("MCO2 cloud check")
	if !printChecks(runChecks(context.Background(), get, pingMySQL)) {
		fmt.Println("Not ready: fix the FAIL lines above, then run again")
		return false
	}
	fmt.Println("Cloud check OK")
	return true
}
