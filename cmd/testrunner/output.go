package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const listSeparator = " | "

var csvHeader = []string{
	"case_id", "kind", "name", "isolation", "run", "started", "duration", "duration_ms",
	"outcome", "detail", "deadlocks", "lock_timeouts", "values_seen", "final_values",
	"versions_by_node", "converged", "notes",
	"tps_all", "tps_writes", "reads", "writes", "errors_1213", "errors_1205", "total_409",
	"other_errors", "pending_at_stop", "drain_ms",
}

const loadColumns = 10

// loadCells are the load columns; they are empty for cases that measure no load.
func loadCells(stats *LoadStats) []string {
	if stats == nil {
		return make([]string, loadColumns)
	}
	return []string{
		strconv.FormatFloat(stats.TPSAll, 'f', 2, 64), strconv.FormatFloat(stats.TPSWrites, 'f', 2, 64),
		strconv.Itoa(stats.Reads), strconv.Itoa(stats.Writes), strconv.Itoa(stats.Errors1213),
		strconv.Itoa(stats.Errors1205), strconv.Itoa(stats.Total409), strconv.Itoa(stats.OtherErrors),
		strconv.FormatInt(stats.PendingAtStop, 10), strconv.FormatInt(stats.DrainMS, 10),
	}
}

func flattenList(items []string) string {
	return strings.Join(items, listSeparator)
}

func flattenMap(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+values[key])
	}
	return strings.Join(parts, "; ")
}

func flattenVersions(versions map[string]map[int64]int) string {
	nodes := make([]string, 0, len(versions))
	for node := range versions {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	var parts []string
	for _, node := range nodes {
		parts = append(parts, versionParts(node, versions[node])...)
	}
	return strings.Join(parts, "; ")
}

func versionParts(node string, byTrip map[int64]int) []string {
	ids := make([]int64, 0, len(byTrip))
	for id := range byTrip {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("%s:%d=%d", node, id, byTrip[id]))
	}
	return parts
}

func csvRow(result Result) []string {
	return append([]string{
		result.CaseID, result.Kind, result.Name, result.Isolation,
		strconv.Itoa(result.Run), result.Started.Format(time.RFC3339), result.Duration,
		strconv.FormatInt(result.DurationMS, 10), result.Outcome, result.Detail,
		strconv.Itoa(result.Deadlocks), strconv.Itoa(result.LockTimeouts),
		flattenList(result.ValuesSeen), flattenMap(result.FinalValues),
		flattenVersions(result.VersionsByNode), strconv.FormatBool(result.Converged),
		flattenList(result.Notes),
	}, loadCells(result.LoadStats)...)
}

func writeCSV(path string, results []Result) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	writeErr := writer.Write(csvHeader)
	for _, result := range results {
		if writeErr != nil {
			break
		}
		writeErr = writer.Write(csvRow(result))
	}
	writer.Flush()
	if writeErr == nil {
		writeErr = writer.Error()
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func writeJSON(path string, results []Result) error {
	encoded, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, encoded, 0o644)
}

func writeOutputs(dir, stamp string, results []Result) error {
	if err := writeJSON(filepath.Join(dir, stamp+".json"), results); err != nil {
		return err
	}
	return writeCSV(filepath.Join(dir, stamp+".csv"), results)
}

func logLine(result Result) string {
	return fmt.Sprintf("%s %-12s %-20s run=%d %s %s",
		result.Started.Format(time.RFC3339), result.CaseID, result.Isolation, result.Run,
		result.Outcome, result.Detail)
}
