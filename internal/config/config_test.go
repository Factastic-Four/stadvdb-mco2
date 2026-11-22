package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("NODE_ROLE", "central")
	t.Setenv("DATABASE_DSN", "dsn")
	t.Setenv("DEFAULT_ISOLATION", "")
	t.Setenv("LISTEN_ADDR", ":9999")
}

func TestFromEnvDefaultsToReadCommittedAndTheTxnLimits(t *testing.T) {
	setBaseEnv(t)
	cfg, err := FromEnv()
	if err != nil || cfg.DefaultIsolation != "READ COMMITTED" {
		t.Errorf("got %q, %v; want READ COMMITTED", cfg.DefaultIsolation, err)
	}
	if cfg.LockWait != 5*time.Second || cfg.RequestTimeout != 30*time.Second {
		t.Errorf("got lock wait %v, request timeout %v; want 5s and 30s",
			cfg.LockWait, cfg.RequestTimeout)
	}
}

func TestFromEnvReadsTheTxnLimits(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("LOCK_WAIT_SECONDS", "1")
	t.Setenv("REQUEST_TIMEOUT_SECONDS", "12")
	cfg, err := FromEnv()
	if err != nil || cfg.LockWait != time.Second || cfg.RequestTimeout != 12*time.Second {
		t.Errorf("got %v, %v, %v", cfg.LockWait, cfg.RequestTimeout, err)
	}
}

func TestFromEnvRejectsBadTxnLimits(t *testing.T) {
	for _, name := range []string{"LOCK_WAIT_SECONDS", "REQUEST_TIMEOUT_SECONDS"} {
		for _, bad := range []string{"0", "-1", "abc", "3601"} {
			setBaseEnv(t)
			t.Setenv(name, bad)
			if _, err := FromEnv(); err == nil {
				t.Errorf("%s=%q should be rejected", name, bad)
			}
		}
	}
}

func TestFromEnvReadsDefaultIsolation(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("DEFAULT_ISOLATION", "rc")
	cfg, err := FromEnv()
	if err != nil || cfg.DefaultIsolation != "rc" {
		t.Errorf("got %q, %v; want rc", cfg.DefaultIsolation, err)
	}
}

func TestFromEnvRejectsBadDefaultIsolation(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("DEFAULT_ISOLATION", "snapshot")
	if _, err := FromEnv(); err == nil {
		t.Error("an unknown isolation level should be rejected at startup")
	}
}

func TestFromEnvRejectsBadRoleAndMissingDSN(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("NODE_ROLE", "mars")
	if _, err := FromEnv(); err == nil {
		t.Error("bad role should fail")
	}
	setBaseEnv(t)
	t.Setenv("DATABASE_DSN", "")
	if _, err := FromEnv(); err == nil {
		t.Error("missing DSN should fail")
	}
}

func TestFromEnvPeerTimeout(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("PEER_TIMEOUT_MS", "")
	cfg, err := FromEnv()
	if err != nil || cfg.PeerTimeout != 2*time.Second {
		t.Errorf("default: got %v, %v; want 2s", cfg.PeerTimeout, err)
	}
	for text, want := range map[string]time.Duration{
		"100": 100 * time.Millisecond, "30000": 30 * time.Second, "1500": 1500 * time.Millisecond,
	} {
		t.Setenv("PEER_TIMEOUT_MS", text)
		if cfg, err := FromEnv(); err != nil || cfg.PeerTimeout != want {
			t.Errorf("%s: got %v, %v; want %v", text, cfg.PeerTimeout, err, want)
		}
	}
}

func TestFromEnvRejectsBadPeerTimeout(t *testing.T) {
	setBaseEnv(t)
	for _, text := range []string{"99", "30001", "0", "-5", "abc", "1.5", " 200"} {
		t.Setenv("PEER_TIMEOUT_MS", text)
		_, err := FromEnv()
		if err == nil || !strings.Contains(err.Error(), "PEER_TIMEOUT_MS") {
			t.Errorf("%q: got %v, want a PEER_TIMEOUT_MS error", text, err)
		}
	}
}

func TestFromEnvReadsClusterSecret(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("CLUSTER_SECRET", "shh")
	cfg, err := FromEnv()
	if err != nil || cfg.ClusterSecret != "shh" {
		t.Errorf("got %q, %v", cfg.ClusterSecret, err)
	}
}

func TestStringNeverShowsSecretOrPassword(t *testing.T) {
	cfg := Config{
		Role: "central", NodeID: "n1", ListenAddr: ":0",
		ClusterSecret: "top-secret-value", DatabaseDSN: "root:dbpassword@tcp(x)/y",
	}
	for _, text := range []string{cfg.String(), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg)} {
		if strings.Contains(text, "top-secret-value") || strings.Contains(text, "dbpassword") {
			t.Errorf("config text leaks a secret: %q", text)
		}
	}
}

func TestFromEnvRequiresAListenAddress(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("LISTEN_ADDR", "")
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "LISTEN_ADDR") {
		t.Errorf("got %v, want an error naming LISTEN_ADDR", err)
	}
	t.Setenv("LISTEN_ADDR", ":7777")
	if cfg, err := FromEnv(); err != nil || cfg.ListenAddr != ":7777" {
		t.Errorf("got %q, %v", cfg.ListenAddr, err)
	}
}

func TestParsePeerTimeoutIsExported(t *testing.T) {
	if got, err := ParsePeerTimeout("250"); err != nil || got != 250*time.Millisecond {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := ParsePeerTimeout("5"); err == nil {
		t.Error("5 ms is below the minimum")
	}
}
