package frontdesk

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"sort"
	"time"
)

// Login is the login doctor's latest check of one sign-in the factory depends on, for the Settings page.
type Login struct {
	Name      string    `json:"name"`
	Status    string    `json:"status"` // ok, soon, expired or unknown
	Detail    string    `json:"detail"`
	CheckedAt time.Time `json:"checked_at"`
}

type Logins struct {
	AsOf   time.Time `json:"as_of"`
	Logins []Login   `json:"logins"`
}

// logins serves the login doctor's state file (doctor.go) read-only; a VM where the doctor has not run yet lists nothing.
func (s *server) logins(w http.ResponseWriter, _ *http.Request) {
	out := []Login{}
	b, err := os.ReadFile(s.cfg.loginsPath)
	if errors.Is(err, fs.ErrNotExist) {
		respond(w, 200, Logins{AsOf: time.Now().In(ist), Logins: out})
		return
	}
	var state map[string]struct {
		Status    string  `json:"status"`
		Detail    string  `json:"detail"`
		CheckedAt float64 `json:"checked_at"`
	}
	if err != nil || json.Unmarshal(b, &state) != nil {
		fail(w, 503, "sign-ins unavailable")
		return
	}
	for name, e := range state {
		if e.Status == "" || e.CheckedAt == 0 {
			continue
		}
		out = append(out, Login{Name: name, Status: e.Status, Detail: e.Detail,
			CheckedAt: time.Unix(0, int64(e.CheckedAt*1e9)).In(ist)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	respond(w, 200, Logins{AsOf: time.Now().In(ist), Logins: out})
}
