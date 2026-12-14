package frontdesk

import (
	"context"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

const usageTimeForm = usage.TimeFormat

type claudeRun = usage.ClaudeRun

// llmCallsPath is the file one-shot `claude -p` calls append their usage to, set when the program starts; empty records nothing.
// A file rather than a write to the database, since the Slack issues job is its own process and the calls leave no transcript.
var llmCallsPath string

func setUsagePath(state string) {
	llmCallsPath = filepath.Join(state, "llm-calls.jsonl")
}

func usageRouter(home string) (usage.RouterSource, accountLogins, accountLogins) {
	key := usage.RouterKey(filepath.Join(home, ".local", "bin", "account-router"))
	return usage.RouterSource{URL: "http://127.0.0.1:2456/admin/usage", Key: key},
		accountLogins{base: "http://127.0.0.1:2456", key: key}, accountLogins{base: "http://127.0.0.1:2455", key: key}
}

func (s *server) initUsage() {
	routes := usage.AccountHTTP{
		Fail: fail, Respond: respond, Decode: loginBody,
		AuthorizeView: func(w http.ResponseWriter, r *http.Request) bool {
			if who, ok := viewer(r); ok && who == primaryAdminLogin {
				return true
			}
			fail(w, 403, "AI usage is Admin's only")
			return false
		},
		AuthorizeEdit: func(w http.ResponseWriter, sender, action string) bool {
			if sender == primaryAdminLogin {
				return true
			}
			fail(w, 403, "accounts are Admin's to "+action)
			return false
		},
		ProviderOK: func(provider string) bool { _, ok := loginHosts[provider]; return ok },
	}
	var read func(context.Context) (usage.AIUsage, error)
	if s.cfg.aiUsage.Key != nil {
		read = s.cfg.aiUsage.Reader(usageConfig())
	}
	var change func(context.Context, string, string, any, any) error
	if s.cfg.routerAdmin.key != nil {
		change = s.cfg.routerAdmin.call
	}
	s.accounts = usage.NewAccounts(usage.RouterChanges(read, change), routes)
	if s.cfg.store != nil {
		// spend comes in with every model call, so it goes by age alone
		s.spendReports = ready[usage.SpendKey, usage.SpendReport]{build: s.spend, fresh: time.Minute}
		s.spendDataset = ready[struct{}, usage.SpendData]{build: s.buildSpend, fresh: time.Minute}
	}
}

func (s *store) usageLedger() usage.Ledger {
	return usage.Ledger{DB: s.db, Writer: s.writer, Config: usageConfig(), Renamed: func() { s.usageRenames.Add(1) }}
}

func usageConfig() usage.Config {
	_, offset := time.Time{}.In(ist).Zone()
	return usage.Config{Zone: factory.FixedZone{Name: ist.String(), OffsetSeconds: offset}}
}

func usagePaths(home string) usage.TrackerPaths {
	return usage.TrackerPaths{Projects: filepath.Join(home, ".claude", "projects"), CallsPath: llmCallsPath}
}

func usageBackground(st *store, home string) pluginRegistry {
	descriptor := usage.Plugin()
	descriptor.Routes, descriptor.Commands = nil, nil
	stream := usage.StreamCodex
	if inventorySSH == "" {
		stream = nil
	}
	tracker := usage.NewStreamingTracker(usagePaths(home), st.usageLedger(), pluginHost{store: st, home: home}, st.markTranscriptsRead, stream)
	return pluginRegistry{{descriptor: descriptor, run: tracker.Tick}}
}

func (s *store) markTranscriptsRead(at time.Time) {
	s.transcriptsRead.Store(at.UnixMilli())
}

func (s *store) rollUpUsage(ctx context.Context, now time.Time) (int64, error) {
	return s.usageLedger().RollUp(ctx, now)
}

func (s *server) buildSpend(ctx context.Context, _ struct{}) (usage.SpendData, error) {
	st := s.cfg.store
	return st.usageLedger().BuildSpend(ctx, segmentFactory, pluginHost{store: st})
}

func (s *server) spend(ctx context.Context, key usage.SpendKey) (usage.SpendReport, error) {
	data, err := s.spendDataset.get(ctx, struct{}{})
	if err != nil {
		return usage.SpendReport{}, err
	}
	return data.Report(key)
}

func usageCommand(get func(string, io.Writer) error, now func() time.Time) pluginBinding {
	descriptor := usage.Plugin()
	descriptor.Routes, descriptor.Ticks = nil, nil
	return pluginBinding{descriptor: descriptor, command: func(_ string, args []string, emit func(factory.CommandOutput) (int, error)) int {
		err := usageConfig().Tokens(args, emit, now(), get)
		if err != nil {
			logger := log.New(commandErrorWriter(emit), log.Prefix(), log.Flags())
			logger.Print(err)
			return 1
		}
		return 0
	}}
}

func usageAdmin(st *store) pluginRegistry {
	descriptor := usage.Plugin()
	descriptor.Routes, descriptor.Ticks, descriptor.Commands = descriptor.Routes[:1], nil, nil
	return pluginRegistry{{descriptor: descriptor, route: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.usageLedger().ServeTokens(w, r, fail)
	})}}
}

func (s *server) usagePublic() pluginRegistry {
	descriptor := usage.Plugin()
	descriptor.Routes, descriptor.Ticks, descriptor.Commands = descriptor.Routes[1:], nil, nil
	return pluginRegistry{{descriptor: descriptor, route: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Pattern {
		case usage.SpendRoute:
			s.liveSpend(w, r)
		case usage.AccountsRoute:
			s.accounts.GetUsage(w, r)
		case usage.OrderRoute:
			s.accounts.SetOrder(w, r)
		case usage.RemoveRoute:
			s.accounts.RemoveAccount(w, r)
		}
	})}}
}

// liveSpend serves the Stats page's Spend section, which is for Admin alone. ?days= is 7, 30 (the default) or all;
// ?segment= (product or factory) keeps that side's spend alone.
func (s *server) liveSpend(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "spend is visible only to Admin")
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	days, ok := usage.SpendRange(r.URL.Query().Get("days"))
	if !ok {
		fail(w, 400, "days must be 7, 30 or all")
		return
	}
	segment := r.URL.Query().Get("segment")
	if segment != "" && segment != segmentProduct && segment != segmentFactory {
		fail(w, 400, "segment must be product or factory")
		return
	}
	report, err := s.spendReports.get(context.WithoutCancel(r.Context()), usage.SpendKey{Days: days, Segment: segment})
	if err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	respond(w, 200, report)
}

// usageTaskNames maps each name a task goes by to its id: the id, its session and its aliases.
func (s *store) usageTaskNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, id FROM tasks UNION ALL SELECT session, id FROM tasks WHERE session <> '' UNION ALL SELECT alias, task_id FROM aliases`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	names := map[string]string{}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			return nil, err
		}
		names[name] = id
	}
	return names, rows.Err()
}

// taskAreas maps each task to its area.
func (s *store) taskAreas(ctx context.Context) (map[string]string, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	areas := make(map[string]string, len(snap.Tasks))
	for _, t := range snap.Tasks {
		areas[t.ID] = t.Area
	}
	return areas, nil
}
