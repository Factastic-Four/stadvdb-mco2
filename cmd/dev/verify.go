package main

import (
	"context"
	"fmt"
	"sort"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/recovery"
)

func verify() bool {
	settings := envfile.Settings()
	timeout, err := config.ParsePeerTimeout(envfile.Lookup(settings, "PEER_TIMEOUT_MS", ""))
	if err != nil {
		fmt.Printf("  FAIL peer timeout: %v\n", err)
		return false
	}
	client := peer.NewClient(config.Config{
		PeerCentralURL: envfile.Lookup(settings, "CENTRAL_URL", ""),
		PeerFrag2URL:   envfile.Lookup(settings, "FRAG2_URL", ""),
		PeerFrag3URL:   envfile.Lookup(settings, "FRAG3_URL", ""),
		ClusterSecret:  envfile.Lookup(settings, "CLUSTER_SECRET", ""),
		PeerTimeout:    max(timeout, 5*time.Second),
	})

	fmt.Println("MCO2 convergence verify (row counts and versions)")
	report := recovery.Verify(context.Background(), client)

	for _, role := range []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3} {
		if _, ok := report.RowCounts[role]; ok {
			fmt.Printf("  node   %-8s rows=%-8d version_sum=%-10d pending_outbox=%d\n",
				role, report.RowCounts[role], report.VersionSums[role], report.PendingOutbox[role])
		}
	}
	sort.Strings(report.Unavailable)
	for _, problem := range report.Unavailable {
		fmt.Printf("  FAIL   unavailable: %s\n", problem)
	}
	for _, mismatch := range report.Mismatches {
		fmt.Printf("  FAIL   %s\n", mismatch)
	}
	if !report.Converged {
		fmt.Println("Verify FAILED")
		return false
	}
	fmt.Println("Verify OK: row counts and versions match across all nodes")
	return true
}
