package status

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
