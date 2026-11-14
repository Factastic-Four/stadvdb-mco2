// Package config reads node configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"stadvdb-mco2/internal/db"
)

const (
	ClusterSecretHeader  = "X-Cluster-Secret"
	DefaultPeerTimeoutMS = 2000
	MinPeerTimeoutMS     = 100
	MaxPeerTimeoutMS     = 30000
)

const (
	RoleCentral = "central"
	RoleFrag2   = "frag2"
	RoleFrag3   = "frag3"
)

type Config struct {
	Role             string // NODE_ROLE: central | frag2 | frag3
	NodeID           string // NODE_ID: free-form label shown in the UI (defaults to Role)
	DatabaseDSN      string // DATABASE_DSN: go-sql-driver/mysql DSN of this node's own MySQL
	PeerCentralURL   string // PEER_CENTRAL_URL: base URL of the central node
	PeerFrag2URL     string // PEER_FRAG2_URL
	PeerFrag3URL     string // PEER_FRAG3_URL
	ListenAddr       string // LISTEN_ADDR (required)
	DefaultIsolation string
	ClusterSecret    string
	PeerTimeout      time.Duration
}

func (c Config) String() string {
	return fmt.Sprintf("node %s (%s) listening on %s", c.NodeID, c.Role, c.ListenAddr)
}

func ParsePeerTimeout(text string) (time.Duration, error) {
	if text == "" {
		return DefaultPeerTimeoutMS * time.Millisecond, nil
	}
	millis, err := strconv.Atoi(text)
	if err != nil || millis < MinPeerTimeoutMS || millis > MaxPeerTimeoutMS {
		return 0, fmt.Errorf("PEER_TIMEOUT_MS must be an integer from %d to %d, got %q",
			MinPeerTimeoutMS, MaxPeerTimeoutMS, text)
	}
	return time.Duration(millis) * time.Millisecond, nil
}

func FromEnv() (Config, error) {
	c := Config{
		Role:           os.Getenv("NODE_ROLE"),
		NodeID:         os.Getenv("NODE_ID"),
		DatabaseDSN:    os.Getenv("DATABASE_DSN"),
		PeerCentralURL: os.Getenv("PEER_CENTRAL_URL"),
		PeerFrag2URL:   os.Getenv("PEER_FRAG2_URL"),
		PeerFrag3URL:   os.Getenv("PEER_FRAG3_URL"),
		ListenAddr:     os.Getenv("LISTEN_ADDR"),

		DefaultIsolation: os.Getenv("DEFAULT_ISOLATION"),
		ClusterSecret:    os.Getenv("CLUSTER_SECRET"),
	}
	timeout, err := ParsePeerTimeout(os.Getenv("PEER_TIMEOUT_MS"))
	if err != nil {
		return c, err
	}
	c.PeerTimeout = timeout
	switch c.Role {
	case RoleCentral, RoleFrag2, RoleFrag3:
	default:
		return c, fmt.Errorf("NODE_ROLE must be central, frag2 or frag3 (got %q)", c.Role)
	}
	if c.DatabaseDSN == "" {
		return c, fmt.Errorf("DATABASE_DSN is required")
	}
	if c.DefaultIsolation != "" {
		if _, err := db.ParseIsolation(c.DefaultIsolation); err != nil {
			return c, fmt.Errorf("DEFAULT_ISOLATION: %w", err)
		}
	}
	if c.NodeID == "" {
		c.NodeID = c.Role
	}
	if c.ListenAddr == "" {
		return c, fmt.Errorf("LISTEN_ADDR is required: set it in the node's env file")
	}
	return c, nil
}
