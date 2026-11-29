package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"stadvdb-mco2/internal/caserun"
	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/sample"
	"stadvdb-mco2/internal/status"
)

const (
	slowNote      = "slow: 20 s of load, then replication drains"
	tripsPageSize = 10
	updatedLayout = "01-02 15:04:05"
)

var (
	clusterRoles  = []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}
	caseLevels    = []string{"RU", "RC", "RR", "SER"}
	failureCases  = []string{"F1", "F2", "F3", "F4"}
	ablationCases = []string{"A1-RC", "A1-RR", "A2-RC", "A2-RR"}
	repeatCases   = []string{"C2R-RU", "C2R-RC", "C2R-RR", "C2R-SER"}
	loadCases     = []string{"V1-RU", "V1-RC", "V1-RR", "V1-SER"}
	unlockedCases = []string{"V1L-RU", "V1L-RC", "V1L-RR", "V1L-SER"}

	concurrencyLabels = []string{"Reads", "Read + write", "Write + write"}
)

type Lister interface {
	ListTrips(ctx context.Context, limit, offset int, search string) ([]db.TripRow, error)
	GetTrip(ctx context.Context, tripID int64) (db.TripRow, error)
	ListConflicts(ctx context.Context, limit int) ([]db.ConflictRow, error)
}

type Peers interface {
	Status(ctx context.Context, role string) (status.Status, error)
	SetDown(ctx context.Context, role string, down bool) error
	Events(ctx context.Context, role string, limit int) ([]eventlog.Event, error)
}

type dbLister struct{ db *sql.DB }

func (l dbLister) ListTrips(
	ctx context.Context, limit, offset int, search string,
) ([]db.TripRow, error) {
	return db.ListTrips(ctx, l.db, limit, offset, search)
}

func (l dbLister) GetTrip(ctx context.Context, tripID int64) (db.TripRow, error) {
	return db.GetTrip(ctx, l.db, tripID)
}

func (l dbLister) ListConflicts(ctx context.Context, limit int) ([]db.ConflictRow, error) {
	return db.ListConflicts(ctx, l.db, limit)
}

func (s *Server) WithLister(lister Lister) *Server {
	s.lister = lister
	return s
}

func (s *Server) WithPeers(peers Peers) *Server {
	s.peers = peers
	return s
}

type isolationChoices struct {
	Selected string
	Levels   []string
}

type tripRowView struct {
	TripID       int64
	TaxiType     string
	Pickup       string
	PULocationID int
	Fare         string
	PickupMonth  int
	Version      int
	UpdatedAt    string
}

type tripsView struct {
	Rows      []tripRowView
	Message   string
	SelfURL   string
	PrevURL   string
	NextURL   string
	HasPrev   bool
	HasNext   bool
	FirstRow  int
	LastRow   int
	Search    string
	Offset    int
	Available bool
	Public    bool
}

type clusterNode struct {
	Role      string
	Reachable bool
	Problem   string
	Status    status.Status
}

type clusterView struct {
	Public bool
	Down   bool
	Notice string
	Nodes  []clusterNode
}

type caseGroup struct {
	Label string
	IDs   []string
	Note  string
}

func caseGroups() []caseGroup {
	groups := []caseGroup{}
	for index, label := range concurrencyLabels {
		ids := []string{}
		for _, level := range caseLevels {
			ids = append(ids, fmt.Sprintf("C%d-%s", index+1, level))
		}
		groups = append(groups, caseGroup{Label: label, IDs: ids})
	}
	return append(groups,
		caseGroup{Label: "Failures", IDs: failureCases},
		caseGroup{Label: "Failures", IDs: caserun.DatabaseCases(), Note: "needs direct database access"},
		caseGroup{Label: "Lock ablation", IDs: ablationCases},
		caseGroup{Label: "Repeatable read", IDs: repeatCases},
		caseGroup{Label: "Load", IDs: loadCases, Note: slowNote},
		caseGroup{Label: "Load, lock=false", IDs: unlockedCases, Note: slowNote},
	)
}

func caseIDs() []string {
	ids := []string{}
	for _, group := range caseGroups() {
		ids = append(ids, group.IDs...)
	}
	return ids
}

func isCaseID(id string) bool {
	for _, known := range caseIDs() {
		if id == known {
			return true
		}
	}
	return false
}

func taxiLabel(taxiType int) string {
	switch taxiType {
	case sample.TaxiTypeYellow:
		return "1 yellow"
	case sample.TaxiTypeGreen:
		return "2 green"
	}
	return strconv.Itoa(taxiType)
}

func toRowView(row db.TripRow) tripRowView {
	return tripRowView{
		TripID:       row.TripID,
		TaxiType:     taxiLabel(row.TaxiType),
		Pickup:       row.PickupDatetime.Format(sample.TimeLayout),
		PULocationID: row.PULocationID,
		Fare:         strconv.FormatFloat(row.FareAmount, 'f', 2, 64),
		PickupMonth:  row.PickupMonth,
		Version:      row.Version,
		UpdatedAt:    row.UpdatedAt.Format(updatedLayout),
	}
}

func tripsURL(search string, offset int) string {
	query := url.Values{}
	if search != "" {
		query.Set("search", search)
	}
	query.Set("offset", strconv.Itoa(offset))
	return "/fragments/trips?" + query.Encode()
}

func parseOffset(text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(text)
	if err != nil || offset < 0 {
		return 0, fmt.Errorf("%w: offset must be a non-negative integer", db.ErrBadListArgs)
	}
	return offset, nil
}

func (s *Server) isolationChoices() isolationChoices {
	choices := isolationChoices{Levels: db.IsolationNames()}
	level, err := db.ParseIsolation(s.cfg.DefaultIsolation)
	if s.cfg.DefaultIsolation != "" && err == nil {
		choices.Selected = db.IsolationName(level)
	}
	return choices
}

func presentRequested(r *http.Request) bool {
	return r.URL.Query().Get("present") == "1"
}

func (s *Server) basePage(page string, r *http.Request) map[string]any {
	present, public, headers := presentRequested(r), isPublic(r), ""
	if !public {
		headers = s.headersJSON()
	}
	path, query, toggleQuery, label := "/", "", "?present=1", "Presenter mode"
	if page == "cluster" {
		path = "/cluster"
	}
	if present {
		query, toggleQuery, label = "?present=1", "", "Normal size"
	}
	return map[string]any{
		"Page": page, "NodeID": s.cfg.NodeID, "Role": s.cfg.Role,
		"HeadersJSON": headers, "Public": public,
		"CrashEnabled": public && s.cfg.PublicCrashToken != "",
		"Present":      present, "NavQuery": query,
		"ToggleURL": path + toggleQuery, "ToggleLabel": label,
	}
}

func (s *Server) tripsFragment(w http.ResponseWriter, r *http.Request) {
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	offset, err := parseOffset(r.URL.Query().Get("offset"))
	view := tripsView{Search: search, Offset: offset, Available: true, Public: isPublic(r)}
	switch {
	case s.Down():
		view.Available = false
		view.Message = "unavailable: this node is in simulated crash"
	case err != nil:
		view.Message = err.Error()
	default:
		view = s.fillTrips(r.Context(), view)
	}
	view.SelfURL = tripsURL(search, offset)
	view.PrevURL = tripsURL(search, max(0, offset-tripsPageSize))
	view.NextURL = tripsURL(search, offset+tripsPageSize)
	s.render(w, "trips", view)
}

func (s *Server) fillTrips(ctx context.Context, view tripsView) tripsView {
	rows, err := s.lister.ListTrips(ctx, tripsPageSize+1, view.Offset, view.Search)
	if err != nil {
		view.Message = readFailureMessage(err)
		return view
	}
	view.HasPrev = view.Offset > 0
	view.HasNext = len(rows) > tripsPageSize
	if view.HasNext {
		rows = rows[:tripsPageSize]
	}
	for _, row := range rows {
		view.Rows = append(view.Rows, toRowView(row))
	}
	if len(rows) > 0 {
		view.FirstRow, view.LastRow = view.Offset+1, view.Offset+len(rows)
	}
	return view
}

func readFailureMessage(err error) string {
	if errors.Is(err, db.ErrBadListArgs) {
		return err.Error()
	}
	log.Printf("list trips: %v", err)
	return "could not read trips from the database"
}
