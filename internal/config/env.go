package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"stadvdb-mco2/internal/db"
)

const (
	envNodeRole           = "NODE_ROLE"
	envNodeID             = "NODE_ID"
	envDatabaseDSN        = "DATABASE_DSN"
	envPeerCentralURL     = "PEER_CENTRAL_URL"
	envPeerFrag2URL       = "PEER_FRAG2_URL"
	envPeerFrag3URL       = "PEER_FRAG3_URL"
	envListenAddr         = "LISTEN_ADDR"
	envDefaultIsolation   = "DEFAULT_ISOLATION"
	envPublicAddr         = "PUBLIC_ADDR"
	envPublicCrashToken   = "PUBLIC_CRASH_TOKEN"
	envPublicCrashSeconds = "PUBLIC_CRASH_SECONDS"
	envClusterSecret      = "CLUSTER_SECRET"
	envPeerTimeoutMS      = "PEER_TIMEOUT_MS"
	envLockWaitSeconds    = "LOCK_WAIT_SECONDS"
	envRequestTimeoutSecs = "REQUEST_TIMEOUT_SECONDS"
)

// FromEnv reads the configuration from the process environment. Every problem is
// reported at once, so a bad env file needs one fix pass, not one restart per mistake.
func FromEnv() (Config, error) {
	return fromLookup(os.Getenv)
}

func fromLookup(lookup func(name string) string) (Config, error) {
	cfg := Config{
		Role:             lookup(envNodeRole),
		NodeID:           lookup(envNodeID),
		DatabaseDSN:      lookup(envDatabaseDSN),
		PeerCentralURL:   lookup(envPeerCentralURL),
		PeerFrag2URL:     lookup(envPeerFrag2URL),
		PeerFrag3URL:     lookup(envPeerFrag3URL),
		ListenAddr:       lookup(envListenAddr),
		PublicAddr:       lookup(envPublicAddr),
		PublicCrashToken: lookup(envPublicCrashToken),
		DefaultIsolation: lookup(envDefaultIsolation),
		ClusterSecret:    lookup(envClusterSecret),
	}

	var peerTimeoutErr, lockWaitErr, requestTimeoutErr, crashForErr error
	cfg.PeerTimeout, peerTimeoutErr = ParsePeerTimeout(lookup(envPeerTimeoutMS))
	cfg.LockWait, lockWaitErr = ParseSeconds(
		envLockWaitSeconds, lookup(envLockWaitSeconds), DefaultLockWaitSeconds)
	cfg.RequestTimeout, requestTimeoutErr = ParseSeconds(
		envRequestTimeoutSecs, lookup(envRequestTimeoutSecs), DefaultRequestTimeoutSecs)

	cfg.PublicCrashFor, crashForErr = ParseSeconds(
		envPublicCrashSeconds, lookup(envPublicCrashSeconds), DefaultPublicCrashSeconds)

	cfg.applyDefaults()
	return cfg, errors.Join(
		peerTimeoutErr, lockWaitErr, requestTimeoutErr, crashForErr, cfg.validate())
}

func (cfg *Config) applyDefaults() {
	if cfg.DefaultIsolation == "" {
		cfg.DefaultIsolation = DefaultIsolationName
	}
	if cfg.NodeID == "" {
		cfg.NodeID = cfg.Role
	}
}

func (cfg Config) validate() error {
	return errors.Join(
		cfg.validateRole(),
		requireValue(envDatabaseDSN, cfg.DatabaseDSN, ""),
		cfg.validateIsolation(),
		requireValue(envListenAddr, cfg.ListenAddr, ": set it in the node's env file"),
	)
}

func (cfg Config) validateRole() error {
	switch cfg.Role {
	case RoleCentral, RoleFrag2, RoleFrag3:
		return nil
	}
	return fmt.Errorf("%s must be %s, %s or %s (got %q)",
		envNodeRole, RoleCentral, RoleFrag2, RoleFrag3, cfg.Role)
}

func (cfg Config) validateIsolation() error {
	if _, err := db.ParseIsolation(cfg.DefaultIsolation); err != nil {
		return fmt.Errorf("%s: %w", envDefaultIsolation, err)
	}
	return nil
}

func requireValue(name, value, hint string) error {
	if value != "" {
		return nil
	}
	return errors.New(name + " is required" + hint)
}

// ParsePeerTimeout reads PEER_TIMEOUT_MS; empty text means the default.
func ParsePeerTimeout(text string) (time.Duration, error) {
	if text == "" {
		return DefaultPeerTimeoutMS * time.Millisecond, nil
	}
	millis, err := parseBoundedInteger(envPeerTimeoutMS, text, MinPeerTimeoutMS, MaxPeerTimeoutMS)
	return time.Duration(millis) * time.Millisecond, err
}

// ParseSeconds reads a whole-second setting; empty text means fallback.
func ParseSeconds(name, text string, fallback int) (time.Duration, error) {
	if text == "" {
		return time.Duration(fallback) * time.Second, nil
	}
	seconds, err := parseBoundedInteger(name, text, 1, maxSecondsSetting)
	return time.Duration(seconds) * time.Second, err
}

func parseBoundedInteger(name, text string, minimum, maximum int) (int, error) {
	value, err := strconv.Atoi(text)
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("%s must be an integer from %d to %d, got %q",
			name, minimum, maximum, text)
	}
	return value, nil
}
