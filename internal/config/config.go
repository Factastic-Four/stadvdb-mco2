// Package config reads node configuration from environment variables.
package config

import (
	"fmt"
	"os"
)

const (
	RoleCentral = "central"
	RoleFrag2   = "frag2"
	RoleFrag3   = "frag3"
)

type Config struct {
	Role           string // NODE_ROLE: central | frag2 | frag3
	NodeID         string // NODE_ID: free-form label shown in the UI (defaults to Role)
	DatabaseDSN    string // DATABASE_DSN: go-sql-driver/mysql DSN of this node's own MySQL
	PeerCentralURL string // PEER_CENTRAL_URL: base URL of the central node
	PeerFrag2URL   string // PEER_FRAG2_URL
	PeerFrag3URL   string // PEER_FRAG3_URL
	ListenAddr     string // LISTEN_ADDR (default :8080)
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
	}
	switch c.Role {
	case RoleCentral, RoleFrag2, RoleFrag3:
	default:
		return c, fmt.Errorf("NODE_ROLE must be central, frag2 or frag3 (got %q)", c.Role)
	}
	if c.DatabaseDSN == "" {
		return c, fmt.Errorf("DATABASE_DSN is required")
	}
	if c.NodeID == "" {
		c.NodeID = c.Role
	}
	if c.ListenAddr == "" {
		c.ListenAddr = ":8080"
	}
	return c, nil
}
