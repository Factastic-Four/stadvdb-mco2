package status

import "encoding/json"

type Status struct {
	Role             string `json:"role"`
	NodeID           string `json:"node_id"`
	Up               bool   `json:"up"`
	DBOK             bool   `json:"db_ok"`
	RowCount         int64  `json:"row_count"`
	PendingOutbox    int64  `json:"pending_outbox"`
	DefaultIsolation string `json:"default_isolation,omitempty"`
	Error            string `json:"error,omitempty"`
}

func (s Status) CountKnown() bool { return s.Up && s.DBOK && s.Error == "" }

func (s Status) MarshalJSON() ([]byte, error) {
	type plain Status
	encoded := struct {
		plain
		RowCount *int64 `json:"row_count,omitempty"`
	}{plain: plain(s)}
	if s.CountKnown() {
		encoded.RowCount = &s.RowCount
	}
	return json.Marshal(encoded)
}
