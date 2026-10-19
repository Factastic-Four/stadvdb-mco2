// Package migrations embeds the SQL files so the node binary can apply them on start.
package migrations

import "embed"

// Files holds 001_trips.sql, 002_outbox.sql, ... applied in filename order.
//
//go:embed *.sql
var Files embed.FS
