package frontdesk

import "time"

type Status struct {
	AsOf time.Time   `json:"as_of"`
	Rows []StatusRow `json:"rows"`
}

type StatusRow struct {
	Area    string    `json:"area"`
	Item    string    `json:"item"`
	Health  string    `json:"health"`
	Needs   string    `json:"needs,omitempty"`
	Updated time.Time `json:"updated"`
	Stale   bool      `json:"stale"`
}
