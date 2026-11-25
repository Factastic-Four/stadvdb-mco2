package main

import (
	"fmt"
	"sync"

	"stadvdb-mco2/internal/harness"
)

type Recorder struct {
	mutex        sync.Mutex
	deadlocks    int
	lockTimeouts int
	valuesSeen   []string
	finalValues  map[string]string
	versions     map[string]map[int64]int
	converged    bool
	notes        []string
	load         *LoadStats
}

func newRecorder() *Recorder {
	return &Recorder{
		finalValues: map[string]string{},
		versions:    map[string]map[int64]int{},
	}
}

func (r *Recorder) CountConflict(response harness.Response) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if response.IsDeadlock() {
		r.deadlocks++
	}
	if response.IsLockTimeout() {
		r.lockTimeouts++
	}
}

func (r *Recorder) SeeValue(value string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.valuesSeen = append(r.valuesSeen, value)
}

func (r *Recorder) SetFinal(label, value string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.finalValues[label] = value
}

func (r *Recorder) Note(format string, args ...any) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.notes = append(r.notes, fmt.Sprintf(format, args...))
}

func (r *Recorder) SetConvergence(report harness.ConvergenceReport) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.converged = report.Converged
	for node, byTrip := range report.Versions {
		r.versions[node] = map[int64]int{}
		for tripID, version := range byTrip {
			r.versions[node][tripID] = version
		}
	}
	for _, mismatch := range report.Mismatches {
		r.notes = append(r.notes, "mismatch: "+mismatch)
	}
}

// SetLoad keeps the numbers of a load run.
func (r *Recorder) SetLoad(stats LoadStats) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.load = &stats
}

func (r *Recorder) apply(result *Result) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	result.Deadlocks = r.deadlocks
	if r.load != nil {
		stats := *r.load
		result.LoadStats = &stats
	}
	result.LockTimeouts = r.lockTimeouts
	result.ValuesSeen = append([]string{}, r.valuesSeen...)
	result.Converged = r.converged
	result.Notes = append([]string{}, r.notes...)
	result.FinalValues = map[string]string{}
	for label, value := range r.finalValues {
		result.FinalValues[label] = value
	}
	result.VersionsByNode = map[string]map[int64]int{}
	for node, byTrip := range r.versions {
		result.VersionsByNode[node] = map[int64]int{}
		for tripID, version := range byTrip {
			result.VersionsByNode[node][tripID] = version
		}
	}
}
