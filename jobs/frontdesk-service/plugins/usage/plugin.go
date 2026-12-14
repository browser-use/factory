package usage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	TokensRoute    = "GET /tokens"
	SpendRoute     = "GET /live/spend"
	AccountsRoute  = "GET /ai-usage"
	OrderRoute     = "POST /ai-usage/order"
	RemoveRoute    = "POST /ai-usage/remove"
	TranscriptTick = "transcripts"
)

func Plugin() factory.Plugin {
	return factory.Plugin{Name: "plugins/usage", Version: "1", Commands: []string{"tokens"},
		Routes: []string{TokensRoute, SpendRoute, AccountsRoute, OrderRoute, RemoveRoute}, Ticks: []string{TranscriptTick}}
}

type commandWriter func(factory.CommandOutput) (int, error)

func (emit commandWriter) Write(body []byte) (int, error) {
	return emit(factory.CommandOutput{Stdout: body})
}

func (cfg Config) Tokens(args []string, emit func(factory.CommandOutput) (int, error), now time.Time, get func(string, io.Writer) error) error {
	return cfg.RunTokens(args, commandWriter(emit), now, get)
}

func (s Ledger) ServeTokens(w http.ResponseWriter, r *http.Request, fail func(http.ResponseWriter, int, string)) {
	totals, err := s.Totals(context.WithoutCancel(r.Context()), r.URL.Query())
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(totals) //nolint:errchkjson // A write failure has no separate response.
}
