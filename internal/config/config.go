// Package config reads node configuration from environment variables.
package config

import (
	"fmt"
	"time"

	"stadvdb-mco2/internal/fragment"
)

const (
	ClusterSecretHeader  = "X-Cluster-Secret"
	DefaultPeerTimeoutMS = 2000
	MinPeerTimeoutMS     = 100
	MaxPeerTimeoutMS     = 30000

	DefaultIsolationName      = "READ COMMITTED"
	DefaultLockWaitSeconds    = 5
	DefaultRequestTimeoutSecs = 30
	maxSecondsSetting         = 3600
	DefaultPublicCrashSeconds = 30
)

const (
	RoleCentral = "central"
	RoleFrag2   = fragment.Frag2
	RoleFrag3   = fragment.Frag3
)

type Config struct {
	Role             string // NODE_ROLE: central | frag2 | frag3
	NodeID           string // NODE_ID: free-form label shown in the UI (defaults to Role)
	DatabaseDSN      string // DATABASE_DSN: go-sql-driver/mysql DSN of this node's own MySQL
	PeerCentralURL   string // PEER_CENTRAL_URL: base URL of the central node
	PeerFrag2URL     string // PEER_FRAG2_URL: base URL of the frag2 node
	PeerFrag3URL     string // PEER_FRAG3_URL: base URL of the frag3 node
	ListenAddr       string // LISTEN_ADDR (required)
	PublicAddr       string // PUBLIC_ADDR: read-only public listener (empty = disabled)
	PublicCrashToken string // PUBLIC_CRASH_TOKEN: enables the public Crash (empty = disabled)
	PublicCrashFor   time.Duration
	DefaultIsolation string // DEFAULT_ISOLATION: defaults to DefaultIsolationName
	ClusterSecret    string // CLUSTER_SECRET: shared secret for /admin and /internal (optional)
	PeerTimeout      time.Duration
	LockWait         time.Duration
	RequestTimeout   time.Duration
}

func (cfg Config) String() string {
	return fmt.Sprintf("node %s (%s) listening on %s", cfg.NodeID, cfg.Role, cfg.ListenAddr)
}
