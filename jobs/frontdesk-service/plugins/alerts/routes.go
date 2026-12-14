package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

type RouteConfig struct {
	Path       string
	Policy     Policy
	ValidLogin func(string) bool
	MayClose   func(string) bool
}

func (cfg RouteConfig) Routes(host factory.Host) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(listRoute, func(w http.ResponseWriter, r *http.Request) { cfg.list(w, r, host) })
	mux.HandleFunc(actionRoute, cfg.action)
	return mux
}

func TasksByID(ctx context.Context, host factory.Host) (map[string]TaskState, error) {
	tasks, err := host.ListTasks(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]TaskState, len(tasks))
	for _, task := range tasks {
		byID[task.ID] = task
	}
	return byID, nil
}

func (cfg RouteConfig) list(w http.ResponseWriter, r *http.Request, host factory.Host) {
	all, err := Latest(r.Context(), cfg.Path)
	if err != nil {
		fail(w, 503, "alerts unavailable")
		return
	}
	open := Open(all)
	if len(open) == 0 {
		respond(w, 200, Alerts{AsOf: time.Now().In(ist), Alerts: open, Groups: []AlertGroup{}})
		return
	}
	ctx := context.WithoutCancel(r.Context())
	tasks, err := TasksByID(ctx, host)
	if err != nil {
		fail(w, 503, "alerts unavailable")
		return
	}
	respond(w, 200, Alerts{AsOf: time.Now().In(ist), Alerts: open, Groups: cfg.Policy.Groups(all, tasks, host.OpenCardsByTask(ctx))})
}

func (cfg RouteConfig) action(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if action != "close" {
		fail(w, 404, "no such action")
		return
	}
	var body struct {
		By string `json:"by"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || !cfg.ValidLogin(body.By) {
		fail(w, 400, "body must be {\"by\": login}")
		return
	}
	if !cfg.MayClose(body.By) {
		fail(w, 403, "this sender cannot close an alert")
		return
	}
	closed, err := Close(r.Context(), cfg.Path, id, body.By)
	if errors.Is(err, ErrNoAlert) {
		fail(w, 404, "no such alert")
		return
	}
	if err != nil {
		fail(w, 503, "could not record the close")
		return
	}
	respond(w, 200, closed)
}

func respond(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body) //nolint:errchkjson // The response is already committed.
}

func fail(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]string{"error": msg})
}
