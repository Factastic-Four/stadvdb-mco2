package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/txn"
)

const (
	defaultEventLimit = 50
	maxEventLimit     = 200
	clusterLogSize    = 50
	clusterLogPerNode = 25
	conflictLimit     = 50
	shortPayloadSize  = 60
)

type clusterLogView struct {
	Down     bool
	Events   []eventlog.Event
	Problems []string
}

type conflictRowView struct {
	TripID    int64
	Version   int
	Source    string
	Winner    string
	Local     string
	Incoming  string
	CreatedAt string
}

type conflictsView struct {
	Down      bool
	OnCentral bool
	Message   string
	Rows      []conflictRowView
}

func parseEventLimit(text string) (int, error) {
	if text == "" {
		return defaultEventLimit, nil
	}

	limit, err := strconv.Atoi(text)
	if err != nil || limit < 1 || limit > maxEventLimit {
		return 0, fmt.Errorf("limit must be an integer from 1 to %d, got %q", maxEventLimit, text)
	}

	return limit, nil
}

func (s *Server) internalEvents(w http.ResponseWriter, r *http.Request) {
	limit, err := parseEventLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, s.events.Recent(limit))
}

func tripFromRow(row db.TripRow) txn.Trip {
	return txn.Trip{
		TripID: row.TripID, TaxiType: row.TaxiType, PickupDatetime: row.PickupDatetime,
		PULocationID: row.PULocationID, FareAmount: row.FareAmount,
		PickupMonth: row.PickupMonth, Version: row.Version, UpdatedAt: row.UpdatedAt,
	}
}

func (s *Server) internalTrip(w http.ResponseWriter, r *http.Request) {
	tripID, err := parseTripID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	row, err := s.lister.GetTrip(r.Context(), tripID)
	if err != nil {
		status, message := mapError(err)
		writeError(w, status, message)
		return
	}

	trip := tripToJSON(tripFromRow(row))
	writeJSON(w, http.StatusOK, Response{Trip: &trip, Version: row.Version, Node: s.cfg.NodeID})
}

func isClusterRole(role string) bool {
	for _, known := range clusterRoles {
		if role == known {
			return true
		}
	}

	return false
}

func (s *Server) cluster(w http.ResponseWriter, r *http.Request) {
	s.render(w, "base", s.basePage("cluster", r))
}

func (s *Server) clusterView(ctx context.Context, notice string) clusterView {
	if s.Down() {
		return clusterView{Down: true}
	}

	return clusterView{Notice: notice, Nodes: s.collectCluster(ctx)}
}

func (s *Server) clusterFragment(w http.ResponseWriter, r *http.Request) {
	view := s.clusterView(r.Context(), "")
	view.Public = isPublic(r)
	s.render(w, "cluster", view)
}

func (s *Server) collectCluster(ctx context.Context) []clusterNode {
	nodes := make([]clusterNode, len(clusterRoles))
	var group sync.WaitGroup
	for index, role := range clusterRoles {
		group.Add(1)
		go func() {
			defer group.Done()
			nodes[index] = s.askNode(ctx, role)
		}()
	}
	group.Wait()

	return nodes
}

func (s *Server) askNode(ctx context.Context, role string) clusterNode {
	result, err := s.peers.Status(ctx, role)
	if err != nil {
		return clusterNode{Role: role, Problem: err.Error()}
	}

	return clusterNode{Role: role, Reachable: true, Status: result}
}

func (s *Server) adminCluster(w http.ResponseWriter, r *http.Request) {
	role, action := r.PathValue("role"), r.PathValue("action")
	if !isClusterRole(role) || (action != "down" && action != "up") {
		writeError(w, http.StatusNotFound, "unknown node or action")
		return
	}
	if s.Down() {
		writeError(w, http.StatusServiceUnavailable, "this node is in simulated crash")
		return
	}

	notice := ""
	if err := s.peers.SetDown(r.Context(), role, action == "down"); err != nil {
		notice = err.Error()
	} else {
		s.events.Addf(eventlog.KindNode, "asked %s to go %s", role, strings.ToUpper(action))
	}

	s.render(w, "cluster", s.clusterView(r.Context(), notice))
}

func (s *Server) clusterLogFragment(w http.ResponseWriter, r *http.Request) {
	if s.Down() {
		s.render(w, "cluster-log", clusterLogView{Down: true})
		return
	}

	events, problems := s.collectEvents(r.Context())
	s.render(w, "cluster-log", clusterLogView{Events: events, Problems: problems})
}

func (s *Server) collectEvents(ctx context.Context) ([]eventlog.Event, []string) {
	perNode := make([][]eventlog.Event, len(clusterRoles))
	problems := make([]string, len(clusterRoles))
	var group sync.WaitGroup
	for index, role := range clusterRoles {
		group.Add(1)
		go func() {
			defer group.Done()
			events, err := s.peers.Events(ctx, role, clusterLogPerNode)
			perNode[index] = events
			if err != nil {
				problems[index] = fmt.Sprintf("%s: %v", role, err)
			}
		}()
	}

	group.Wait()
	return mergeEvents(perNode, clusterLogSize), nonEmpty(problems)
}

func mergeEvents(perNode [][]eventlog.Event, limit int) []eventlog.Event {
	merged := []eventlog.Event{}
	for _, events := range perNode {
		merged = append(merged, events...)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].Time.After(merged[j].Time)
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged
}

func nonEmpty(items []string) []string {
	kept := []string{}
	for _, item := range items {
		if item != "" {
			kept = append(kept, item)
		}
	}

	return kept
}

func shortPayload(raw []byte) string {
	var trip struct {
		TaxiType     int
		PULocationID int
		FareAmount   float64
		Deleted      int
	}
	if err := json.Unmarshal(raw, &trip); err != nil {
		return string(raw[:min(len(raw), shortPayloadSize)])
	}
	text := fmt.Sprintf("fare %.2f, taxi %d, location %d",
		trip.FareAmount, trip.TaxiType, trip.PULocationID)
	if trip.Deleted != 0 {
		text += ", deleted"
	}
	return text
}

func toConflictView(row db.ConflictRow) conflictRowView {
	return conflictRowView{
		TripID:    row.TripID,
		Version:   row.Version,
		Source:    row.SourceNode,
		Winner:    row.WinnerNode,
		Local:     shortPayload(row.LocalPayload),
		Incoming:  shortPayload(row.IncomingPayload),
		CreatedAt: row.CreatedAt.Format(updatedLayout),
	}
}

func (s *Server) conflictsView(ctx context.Context) conflictsView {
	if s.Down() {
		return conflictsView{Down: true}
	}
	if s.cfg.Role != config.RoleCentral {
		return conflictsView{}
	}

	view := conflictsView{OnCentral: true}
	rows, err := s.lister.ListConflicts(ctx, conflictLimit)
	if err != nil {
		log.Printf("list conflicts: %v", err)
		view.Message = "could not read the conflict log from the database"
		return view
	}

	for _, row := range rows {
		view.Rows = append(view.Rows, toConflictView(row))
	}

	return view
}

func (s *Server) conflictsFragment(w http.ResponseWriter, r *http.Request) {
	s.render(w, "conflicts", s.conflictsView(r.Context()))
}
