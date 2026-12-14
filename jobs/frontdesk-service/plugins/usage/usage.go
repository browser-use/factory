package usage

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/internal/sqltx"
)

const (
	usageChunk     = 1 << 20                // bytes of a file read per transaction, which holds SQLite's one writer for milliseconds
	usagePause     = 100 * time.Millisecond // between chunks, so loading all history stays in the background
	usageBatch     = 200                    // rows of a VM's Codex log per transaction
	usageVMSlots   = 4                      // VMs read at once, so one slow or hung VM never holds up the others past their deletion
	TimeFormat     = "2006-01-02T15:04:05.000Z"
	serviceWorker  = "worker"
	serviceUnnamed = "unnamed"
)

type Row struct {
	UID        string `json:"uid"`
	At         string `json:"at"`
	Service    string `json:"service"`
	Task       string `json:"task,omitempty"`
	Session    string `json:"session,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Model      string `json:"model"`
	Input      int64  `json:"input"`
	CacheRead  int64  `json:"cache_read"`
	CacheWrite int64  `json:"cache_write"`
	Output     int64  `json:"output"`
	Source     string `json:"source"`
}

// Save stores the rows and moves source to position, together. A row seen again only fills in a task it lacked. renamed, if
// set, brings the earlier rows of its session into line with a name that came after them.
func (s Ledger) Save(ctx context.Context, rows []Row, source string, position int64, name string, renamed *Row) error {
	err := sqltx.Run(ctx, s.Writer, func(tx *sql.Tx) error {
		folded, err := usageFolded(ctx, tx, s.Config.location())
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.At < folded {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO llm_usage (uid, at, service, task, session, session_id, model, input, cache_read, cache_write, output, source)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(uid) DO UPDATE SET task = excluded.task WHERE llm_usage.task = '' AND excluded.task <> ''`,
				r.UID, r.At, r.Service, r.Task, r.Session, r.SessionID, r.Model, r.Input, r.CacheRead, r.CacheWrite, r.Output, r.Source); err != nil {
				return err
			}
		}
		if renamed != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE llm_usage SET service = ?, task = ?, session = ? WHERE session_id = ?`, renamed.Service, renamed.Task, renamed.Session, renamed.SessionID); err != nil {
				return err
			}
		}
		if source != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO llm_usage_positions (source, position, name) VALUES (?, ?, ?)
				ON CONFLICT(source) DO UPDATE SET position = excluded.position, name = excluded.name`, source, position, name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if renamed != nil && s.Renamed != nil {
		s.Renamed()
	}
	return nil
}

var resumedName = regexp.MustCompile(`-\d+$`)

// taskOf is the task a session name belongs to: resumed sessions like x-2 and x-3 count under x.
func taskOf(names map[string]string, name string) string {
	for {
		if id, ok := names[name]; ok {
			return id
		}
		base := resumedName.ReplaceAllString(name, "")
		if base == name {
			return ""
		}
		name = base
	}
}

// Relink fills in the task of worker rows written before their task had a record.
func (s Ledger) Relink(ctx context.Context, names map[string]string) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT session FROM llm_usage WHERE service = ? AND task = ''`, serviceWorker)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var sessions []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		sessions = append(sessions, s)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, session := range sessions {
		if id := taskOf(names, session); id != "" {
			if _, err := s.Writer.ExecContext(ctx, `UPDATE llm_usage SET task = ? WHERE service = ? AND task = '' AND session = ?`, id, serviceWorker, session); err != nil {
				return err
			}
		}
	}
	return nil
}

type claudeUsage struct {
	In         int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	Out        int64 `json:"output_tokens"`
}

// ClaudeRun is what `claude -p --output-format json` prints when it ends. It totals the whole run, per model.
type ClaudeRun struct {
	IsError    bool        `json:"is_error"`
	Result     string      `json:"result"`
	SessionID  string      `json:"session_id"`
	Cost       float64     `json:"total_cost_usd"`
	Usage      claudeUsage `json:"usage"`
	ModelUsage map[string]struct {
		In         int64 `json:"inputTokens"`
		CacheRead  int64 `json:"cacheReadInputTokens"`
		CacheWrite int64 `json:"cacheCreationInputTokens"`
		Out        int64 `json:"outputTokens"`
	} `json:"modelUsage"`
}

// Record appends the run's usage for the tracker to load. Tokens already spent are recorded even if the run failed.
func (r ClaudeRun) Record(path, service string) {
	if path == "" || r.SessionID == "" {
		return
	}
	var lines bytes.Buffer
	at := time.Now().UTC().Format(TimeFormat)
	for model, u := range r.ModelUsage {
		line, err := json.Marshal(Row{UID: r.SessionID + "/" + model, At: at, Service: service, SessionID: r.SessionID, Model: model,
			Input: u.In, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Out, Source: "claude-p"})
		if err == nil {
			lines.Write(append(line, '\n'))
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // The usage log path comes from operator configuration.
	if err == nil {
		_, err = f.Write(lines.Bytes())
		_ = f.Close()
	}
	if err != nil {
		slog.Error(fmt.Sprintf("llm usage: record %s: %v", service, err))
	}
}

// Ledger is the in-process accounting adapter. It uses the existing pools so
// usage and task writes still serialize through the same SQLite writer.
type Ledger struct {
	DB, Writer *sql.DB
	Config     Config
	Renamed    func()
}

// Config selects the calendar used by reports, CLI dates and rollups.
type Config struct {
	Zone factory.FixedZone `json:"zone"`
}

func (cfg Config) location() *time.Location {
	return time.FixedZone(cfg.Zone.Name, cfg.Zone.OffsetSeconds)
}

func (cfg Config) dayOffset() string { return fmt.Sprintf("%+d seconds", cfg.Zone.OffsetSeconds) }

type TrackerPaths struct {
	Projects  string `json:"projects"`
	CallsPath string `json:"callsPath"`
}

// Tracker loads every source into llm_usage in the background, without starting any Claude process.
type Tracker struct {
	paths  TrackerPaths
	store  Ledger
	host   factory.Host
	pause  time.Duration
	read   func(time.Time)
	stream func(context.Context, string, string, func([]byte) error) error

	pos       map[string]int64  // file -> bytes read
	names     map[string]string // session id -> session name
	permanent map[string]bool
	tasks     map[string]string
}

func NewTracker(paths TrackerPaths, store Ledger, host factory.Host, read func(time.Time)) *Tracker {
	return NewStreamingTracker(paths, store, host, read, StreamCodex)
}

func NewStreamingTracker(paths TrackerPaths, store Ledger, host factory.Host, read func(time.Time),
	stream func(context.Context, string, string, func([]byte) error) error) *Tracker {
	return &Tracker{paths: paths, store: store, host: host, pause: usagePause, read: read, stream: stream}
}

func (u *Tracker) Tick(ctx context.Context, id string) {
	if id == TranscriptTick {
		u.Run(ctx)
	}
}

func (u *Tracker) Run(ctx context.Context) {
	if err := u.Load(context.WithoutCancel(ctx)); err != nil {
		slog.Error(fmt.Sprintf("llm usage: %v", err))
		return
	}
	if u.stream != nil {
		go func() {
			for {
				if err := u.ReadCodex(ctx); err != nil {
					slog.Error(fmt.Sprintf("llm usage: codex: %v", err))
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Minute): // well inside the hour a finished task's VM is kept
				}
			}
		}()
	}
	for {
		started := time.Now()
		if err := u.ReadFiles(ctx); err != nil {
			slog.Error(fmt.Sprintf("llm usage: %v", err))
		} else if u.read != nil {
			u.read(started)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

func (u *Tracker) Load(ctx context.Context) error {
	u.pos, u.names = map[string]int64{}, map[string]string{}
	rows, err := u.store.DB.QueryContext(ctx, `SELECT source, position, name FROM llm_usage_positions WHERE source NOT LIKE 'vm:%'`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var path, name string
		var pos int64
		if err := rows.Scan(&path, &pos, &name); err != nil {
			return err
		}
		u.pos[path] = pos
		if name != "" {
			u.names[strings.TrimSuffix(filepath.Base(path), ".jsonl")] = name
		}
	}
	return rows.Err()
}

// classify is the stable service name of a session and its task, where it has one.
func (u *Tracker) classify(name string) (service, task string) {
	switch {
	case name == "":
		return serviceUnnamed, ""
	case u.permanent[name] || strings.HasPrefix(name, "Front desk"):
		return name, ""
	case strings.HasPrefix(name, "Side chat"):
		return "side-chat", ""
	case strings.HasPrefix(name, "alert-review-"):
		return "alert-review", ""
	}
	return serviceWorker, taskOf(u.tasks, name)
}

// ReadFiles reads what is new in the one-shot calls' file and in every transcript, sub-agents' included.
func (u *Tracker) ReadFiles(ctx context.Context) error {
	var err error
	if u.permanent, err = u.host.PermanentSessions(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if u.tasks, err = u.host.TaskNames(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	var failed []error
	if u.paths.CallsPath != "" {
		if info, err := os.Stat(u.paths.CallsPath); err == nil {
			failed = append(failed, u.readFile(ctx, u.paths.CallsPath, info.Size()))
		}
	}
	err = filepath.WalkDir(u.paths.Projects, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") || ctx.Err() != nil {
			//nolint:nilerr // skip files that can no longer be read
			return nil // a file that went away is simply no longer read
		}
		if info, err := d.Info(); err == nil && info.Size() != u.pos[path] {
			failed = append(failed, u.readFile(ctx, path, info.Size()))
		}
		return nil
	})
	return errors.Join(append(failed, err)...)
}

// readFile saves a file's complete lines from its position on, one chunk per transaction. A line still being written waits. A
// file that shrank was rewritten, so it is read again from the start; the uids keep that from counting twice.
func (u *Tracker) readFile(ctx context.Context, path string, size int64) error {
	f, err := os.Open(path) //nolint:gosec // The usage path comes from configured transcript and usage log directories.
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	pos := u.pos[path]
	if size < pos {
		pos = 0
	}
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	buf := make([]byte, usageChunk)
	for pos < size && ctx.Err() == nil {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-pos)], pos)
		if err != nil && err != io.EOF {
			return fmt.Errorf("%s: %w", path, err)
		}
		end := bytes.LastIndexByte(buf[:n], '\n')
		if end < 0 {
			if pos+int64(n) >= size {
				return nil
			}
			buf = make([]byte, 2*len(buf)) // one line longer than the buffer
			continue
		}
		var rows []Row
		renamed := false
		for line := range bytes.Lines(buf[:end+1]) {
			if path == u.paths.CallsPath {
				var r Row
				if json.Unmarshal(line, &r) == nil {
					rows = append(rows, r)
				}
				continue
			}
			r, name := usageFromTranscript(line, path)
			if name != "" && name != u.names[session] {
				u.names[session], renamed = name, true
			}
			if r != nil {
				rows = append(rows, *r)
			}
		}
		for i := range rows {
			if path != u.paths.CallsPath {
				u.stamp(&rows[i])
			}
		}
		pos += int64(end) + 1
		var rename *Row
		if renamed {
			rename = &Row{SessionID: session}
			u.stamp(rename)
		}
		if err := u.store.Save(context.WithoutCancel(ctx), rows, path, pos, u.names[session], rename); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		u.pos[path] = pos
		select {
		case <-ctx.Done():
		case <-time.After(u.pause):
		}
	}
	return nil
}

// stamp names a transcript row's service and task from its session, a sub-agent's being the session that started it.
func (u *Tracker) stamp(r *Row) {
	name := u.names[r.SessionID]
	r.Service, r.Task = u.classify(name)
	r.Session = name
	if name == "" {
		r.Session = r.SessionID
	}
}

var (
	assistantMark = []byte(`"type":"assistant"`)
	agentNameMark = []byte(`"type":"agent-name"`)
)

// usageFromTranscript reads a transcript line: an API reply is a row, and a session's name comes back on its own. A reply's lines
// repeat its message id, which the rows' uid folds into one. A forked session's file starts with copies of its source's replies,
// which say so by a session_id other than their sessionId: the source's file counts those. A reply with no tokens was never an API
// call: Claude Code writes them for its own messages (model <synthetic>), and forks of Front desk have them with the tokens blanked.
func usageFromTranscript(line []byte, path string) (*Row, string) {
	if !bytes.Contains(line, assistantMark) && !bytes.Contains(line, agentNameMark) {
		return nil, ""
	}
	var l struct {
		Type      string `json:"type"`
		AgentName string `json:"agentName"`
		Timestamp string `json:"timestamp"`
		SessionID string `json:"sessionId"`
		Origin    string `json:"session_id"`
		Message   struct {
			ID    string      `json:"id"`
			Model string      `json:"model"`
			Usage claudeUsage `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil {
		return nil, ""
	}
	sub := strings.Contains(path, string(filepath.Separator)+"subagents"+string(filepath.Separator))
	if l.Type == "agent-name" && !sub {
		return nil, l.AgentName
	}
	u := l.Message.Usage
	if l.Type != "assistant" || l.Message.ID == "" || (l.Origin != "" && l.Origin != l.SessionID) || u.In+u.CacheRead+u.CacheWrite+u.Out == 0 {
		return nil, ""
	}
	source := "claude"
	if sub {
		source = "claude-subagent"
	}
	return &Row{UID: l.Message.ID, At: l.Timestamp, SessionID: l.SessionID, Model: l.Message.Model,
		Input: u.In, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Out, Source: source}, ""
}

// ReadCodex reads the Codex logs of every VM in the inventory. Polling inside the hour a finished task's VM is kept takes all of a task's
// calls without touching the deletion rules; a VM deleted before its first read is gone.
func (u *Tracker) ReadCodex(ctx context.Context) error {
	vms, err := u.host.ListMachines(ctx)
	if err != nil {
		return err
	}
	tasks, err := u.host.TaskNames(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	if err := u.store.Relink(context.WithoutCancel(ctx), tasks); err != nil {
		return err
	}
	var (
		mu     sync.Mutex
		failed []string
		wg     sync.WaitGroup
		slots  = make(chan struct{}, usageVMSlots)
	)
	for _, vm := range vms {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := u.readVM(ctx, vm, tasks); err != nil {
				mu.Lock()
				failed = append(failed, vm.Name+": "+err.Error())
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d VMs unread, next pass retries: %s", len(failed), len(vms), trimTo(strings.Join(failed, "; "), 300))
	}
	return nil
}

// codexScript prints the lines that matter of the logs changed since the last full read (since 0: all of them), at the VM's lowest
// priority, and fails if any step did, so the read is retried; grep's 1 only means a log with no such line. Its session_meta lines
// are left out: they hold the whole system prompt, and nothing here needs them.
func codexScript(since, now int64) string {
	age := ""
	if since > 0 {
		age = fmt.Sprintf("-mmin -%d", (now-since)/60+15)
	}
	return fmt.Sprintf(`cd ~/.codex/sessions 2>/dev/null || exit 0
export LC_ALL=C
set -o pipefail
nice -n 19 find . -name '*.jsonl' %s -print0 | sort -z | nice -n 19 xargs -0 -r bash -c 'grep -hE "^.{0,80}\"type\":\"(token_usage_record|turn_context)\"" "$@"; [ $? -le 1 ]' _
`, age)
}

// readVM loads one VM's new Codex usage. A log names the model only on its turn_context lines.
func (u *Tracker) readVM(ctx context.Context, vm factory.Machine, tasks map[string]string) error {
	key := "vm:" + vm.Name
	var since int64
	err := u.store.DB.QueryRowContext(context.WithoutCancel(ctx), `SELECT position FROM llm_usage_positions WHERE source = ?`, key).Scan(&since)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	service, task := "codex-review", ""
	if vm.Permanent && vm.Host != "" {
		service = "codex-" + vm.Name
	} else if !vm.Permanent {
		task = taskOf(tasks, vm.Name)
		if words := strings.Fields(vm.Comment); task == "" && len(words) > 0 {
			task = taskOf(tasks, strings.TrimSuffix(words[0], ":"))
		}
	}
	if task != "" { // calls read before the task had a record
		if _, err := u.store.Writer.ExecContext(context.WithoutCancel(ctx), `UPDATE llm_usage SET task = ? WHERE source = ? AND task = ''`, task, "codex:"+vm.Name); err != nil {
			return err
		}
	}
	limit := 5 * time.Minute
	if since == 0 {
		limit = 30 * time.Minute // a first read of a VM with years of logs
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	models := map[string]string{}
	var batch []Row
	start := time.Now().Unix()
	flush := func() error {
		err := u.store.Save(context.WithoutCancel(ctx), batch, "", 0, "", nil)
		batch = batch[:0]
		select {
		case <-ctx.Done():
		case <-time.After(u.pause):
		}
		return err
	}
	if err := u.stream(ctx, vm.Host, codexScript(since, start), func(line []byte) error {
		r := parseCodexLine(line, models)
		if r == nil {
			return nil
		}
		r.Service, r.Task, r.Source = service, task, "codex:"+vm.Name
		if batch = append(batch, *r); len(batch) >= usageBatch {
			return flush()
		}
		return nil
	}); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	return u.store.Save(context.WithoutCancel(ctx), nil, key, start, "", nil)
}

// parseCodexLine reads one log line: a turn_context notes the turn's model, and a token_usage_record is one API reply. Codex counts
// cached tokens inside input_tokens; rows don't.
func parseCodexLine(line []byte, models map[string]string) *Row {
	var l struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Payload   struct {
			TurnID     string `json:"turn_id"`
			Model      string `json:"model"`
			ThreadID   string `json:"thread_id"`
			ResponseID string `json:"response_id"`
			Usage      struct {
				In         int64 `json:"input_tokens"`
				Cached     int64 `json:"cached_input_tokens"`
				CacheWrite int64 `json:"cache_write_input_tokens"`
				Out        int64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return nil
	}
	p := l.Payload
	if l.Type == "turn_context" {
		models[p.TurnID] = p.Model
		return nil
	}
	if l.Type != "token_usage_record" || p.ResponseID == "" {
		return nil
	}
	model := models[p.TurnID]
	if model == "" {
		model = "unknown"
	}
	return &Row{UID: p.ResponseID, At: l.Timestamp, Session: p.ThreadID, SessionID: p.ThreadID, Model: model,
		Input: max(p.Usage.In-p.Usage.Cached-p.Usage.CacheWrite, 0), CacheRead: p.Usage.Cached, CacheWrite: p.Usage.CacheWrite, Output: p.Usage.Out}
}

// streamVM runs a script on a VM, or here for this machine, and hands over its output line by line.
// StreamCodex runs the log reader locally when host is empty, or over SSH.
func StreamCodex(ctx context.Context, host, script string, line func([]byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-s")
	if host != "" {
		cmd = exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", host, "bash -s") //nolint:gosec // The VM name comes from the operator VM inventory.
	}
	cmd.Stdin = strings.NewReader(script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lineErr := eachLine(out, line)
	if lineErr != nil {
		cancel()
	}
	if err := cmd.Wait(); err != nil && lineErr == nil {
		return fmt.Errorf("%w: %s", err, trimTo(strings.TrimSpace(stderr.String()), 200))
	}
	return lineErr
}

func trimTo(text string, limit int) string {
	text = strings.TrimSpace(text)
	return text[:min(len(text), limit)]
}

func eachLine(r io.Reader, line func([]byte) error) error {
	buf := make([]byte, 0, usageChunk)
	chunk := make([]byte, usageChunk)
	for {
		n, err := r.Read(chunk)
		buf = append(buf, chunk[:n]...)
		end := bytes.LastIndexByte(buf, '\n')
		if end >= 0 {
			for l := range bytes.Lines(buf[:end+1]) {
				if err := line(l); err != nil {
					return err
				}
			}
			buf = append(buf[:0], buf[end+1:]...)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// usagePrice is a model's list price in USD per million tokens. A request whose prompt (input, cache reads and writes) is over
// LongOver tokens pays Long for all of its tokens.
type usagePrice struct {
	Input, CacheRead, CacheWrite, Output float64
	LongOver                             int64
	Long                                 *usagePrice
}

// usagePrices holds standard-tier list prices. A model not here is unpriced, never guessed.
// Claude: CacheWrite is the 1-hour rate, since rows don't split writes by
// lifetime (the 5-minute rate: Opus $5, Sonnet $2.50, Haiku $0.125).
// Codex: CacheWrite is the 30-minute rate, the API's default. Plans aren't billed per token; this shows the API cost.
var usagePrices = map[string]usagePrice{
	"claude-opus-5-5":   {Input: 4, CacheRead: 0.20, CacheWrite: 8, Output: 20},
	"claude-sonnet-5-5": {Input: 2, CacheRead: 0.10, CacheWrite: 4, Output: 10},
	"claude-haiku-5-5": {Input: 0.10, CacheRead: 0.01, CacheWrite: 0.20, Output: 0.50,
		LongOver: 100_000, Long: &usagePrice{Input: 0.50, CacheRead: 0.05, CacheWrite: 1, Output: 2.50}},
	"gpt-6.1-sol": {Input: 2, CacheRead: 0.10, CacheWrite: 2.50, Output: 10,
		LongOver: 272_000, Long: &usagePrice{Input: 4, CacheRead: 0.20, CacheWrite: 5, Output: 15}},
	"gpt-6.2-sol": {Input: 2, CacheRead: 0.10, CacheWrite: 2.50, Output: 10,
		LongOver: 272_000, Long: &usagePrice{Input: 4, CacheRead: 0.20, CacheWrite: 5, Output: 15}},
	"gpt-6.1-terra": {Input: 1, CacheRead: 0.05, CacheWrite: 1.25, Output: 5,
		LongOver: 272_000, Long: &usagePrice{Input: 2, CacheRead: 0.10, CacheWrite: 2.50, Output: 7.50}},
}

// usageCost is what one call costs at list prices; false means its model has no price. Worked out on every read and stored only
// in a folded day's row, so correcting a price rewrites the last usageKeepDays days.
func usageCost(model string, input, cacheRead, cacheWrite, output int64) (float64, bool) {
	p, ok := usagePrices[model]
	if !ok {
		return 0, false
	}
	if p.Long != nil && input+cacheRead+cacheWrite > p.LongOver {
		p = *p.Long
	}
	return (float64(input)*p.Input + float64(cacheRead)*p.CacheRead + float64(cacheWrite)*p.CacheWrite + float64(output)*p.Output) / 1e6, true
}

// Total is one line of `frontdesk-service tokens`.
type Total struct {
	Keys           map[string]string `json:"keys"`
	CostUSD        float64           `json:"cost_usd"` // an estimate at list prices, leaving out UnpricedTokens
	UnpricedTokens int64             `json:"unpriced_tokens"`
	Calls          int64             `json:"calls"`
	Input          int64             `json:"input"`
	CacheRead      int64             `json:"cache_read"`
	CacheWrite     int64             `json:"cache_write"`
	Output         int64             `json:"output"`
	Total          int64             `json:"total"`
}

// usageGroups are what the command can group by.
var usageGroups = map[string]string{"service": "service", "model": "model", "task": "task", "session": "session", "source": "source",
	"day": "date(at, ?)"}

// Totals answers one question from the saved rows, costliest first. Rows are added up here because the price of each depends
// on its model and its own prompt length. The filters come as query values from the command.
func (s Ledger) Totals(ctx context.Context, q url.Values) ([]Total, error) {
	var by, cols []string
	where, args := "1", []any{}
	for _, g := range strings.Split(q.Get("by"), ",") {
		col, ok := usageGroups[g]
		if !ok {
			return nil, fmt.Errorf("cannot group by %q", g)
		}
		if g == "day" {
			args = append(args, s.Config.dayOffset())
		}
		by, cols = append(by, g), append(cols, col)
	}
	for _, f := range []string{"service", "model", "task", "session", "source"} {
		if v := q.Get(f); v != "" {
			where += " AND " + f + " = ?"
			args = append(args, v)
		}
	}
	if v := q.Get("since"); v != "" {
		where += " AND at >= ?"
		args = append(args, v)
	}
	if v := q.Get("until"); v != "" {
		where += " AND at < ?"
		args = append(args, v)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+strings.Join(cols, ", ")+`, model, input, cache_read, cache_write, output, calls, cost FROM llm_usage WHERE `+where, args...) //nolint:gosec // SQL columns and filters are selected from constant definitions; query values are bound.
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var (
		model                          string
		input, read, write, out, calls int64
		fixed                          sql.NullFloat64 // a folded row's cost
		keys                           = make([]string, len(by))
		dest                           = make([]any, 0, len(by)+5)
		sums                           = map[string]*Total{}
	)
	for i := range keys {
		dest = append(dest, &keys[i])
	}
	dest = append(dest, &model, &input, &read, &write, &out, &calls, &fixed)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		id := fmt.Sprintf("%q", keys)
		t := sums[id]
		if t == nil {
			t = &Total{Keys: map[string]string{}}
			for i, g := range by {
				t.Keys[g] = keys[i]
			}
			sums[id] = t
		}
		tokens := input + read + write + out
		t.Calls += calls
		t.Input += input
		t.CacheRead += read
		t.CacheWrite += write
		t.Output += out
		t.Total += tokens
		if fixed.Valid {
			t.CostUSD += fixed.Float64
		} else if cost, ok := usageCost(model, input, read, write, out); ok && calls == 1 { // a folded row with no cost had no price
			t.CostUSD += cost
		} else {
			t.UnpricedTokens += tokens
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	totals := make([]Total, 0, len(sums))
	for _, t := range sums {
		totals = append(totals, *t)
	}
	slices.SortFunc(totals, func(a, b Total) int {
		return cmp.Or(cmp.Compare(b.CostUSD, a.CostUSD), cmp.Compare(b.Total, a.Total), cmp.Compare(fmt.Sprint(a.Keys), fmt.Sprint(b.Keys)))
	})
	return totals, nil
}

const tokensUsage = `usage: frontdesk-service tokens [-by service,model,task,session,source,day] [-service x] [-model x] [-task x] [-session x] [-source x]
       [-since 7d|24h|2026-11-01] [-until 2026-11-07] [-top n] [-json]
Tokens of every LLM call in the factory, as recorded, and what they would cost at list prices, costliest first. Dates are {zone}. The default is by service, last 7 days.
cost_usd is an estimate for comparing, not the bill: Codex on a ChatGPT plan isn't billed per token. Models with no published price show under unpriced and are left out of cost_usd.
Calls older than 30 days are kept per {zone} day, model, service, task, session and source, at the prices of the day they were folded,
so a -since or -until older than that counts whole days. A one-shot claude -p row totals its run.`

// usageTime reads 7d, 24h or a date in the configured zone.
func usageTime(s string, now time.Time, zone *time.Location) (string, error) {
	if s == "" {
		return "", nil
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && strings.HasSuffix(s, "d") {
		return now.Add(-time.Duration(n) * 24 * time.Hour).UTC().Format(TimeFormat), nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d).UTC().Format(TimeFormat), nil
	}
	day, err := time.ParseInLocation("2006-01-02", s, zone)
	if err != nil {
		return "", fmt.Errorf("%q is not like 7d, 24h or 2026-11-01", s)
	}
	return day.UTC().Format(TimeFormat), nil
}

// RunTokens is `frontdesk-service tokens`.
func (cfg Config) RunTokens(args []string, out io.Writer, now time.Time, get func(string, io.Writer) error) error {
	fl := flag.NewFlagSet("tokens", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	by := fl.String("by", "service", "")
	since := fl.String("since", "7d", "")
	until := fl.String("until", "", "")
	top := fl.Int("top", 0, "")
	asJSON := fl.Bool("json", false, "")
	filters := map[string]*string{}
	for _, f := range []string{"service", "model", "task", "session", "source"} {
		filters[f] = fl.String(f, "", "")
	}
	if err := fl.Parse(args); err != nil {
		return errors.New(strings.ReplaceAll(tokensUsage, "{zone}", cfg.Zone.Name))
	}
	q := url.Values{"by": {*by}}
	for f, v := range filters {
		q.Set(f, *v)
	}
	for name, v := range map[string]string{"since": *since, "until": *until} {
		at, err := usageTime(v, now, cfg.location())
		if err != nil {
			return err
		}
		q.Set(name, at)
	}
	var raw bytes.Buffer
	if err := get("tokens?"+q.Encode(), &raw); err != nil {
		return err
	}
	var totals []Total
	if err := json.Unmarshal(raw.Bytes(), &totals); err != nil {
		return err
	}
	shown := totals
	if *top > 0 && *top < len(totals) {
		shown = totals[:*top]
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(shown)
	}
	return printUsage(out, strings.Split(*by, ","), shown, totals)
}

// printUsage writes the shown lines, then the total of all lines, so -top never shrinks the total.
func printUsage(out io.Writer, groups []string, shown, all []Total) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(w, "%s\tcost_usd\tunpriced\tcalls\tinput\tcache_read\tcache_write\toutput\ttotal\t\n", strings.ToUpper(strings.Join(groups, "\t")))
	line := func(t Total) {
		cost := fmt.Sprintf("%.2f", t.CostUSD)
		if t.CostUSD == 0 && t.UnpricedTokens > 0 {
			cost = "unpriced"
		}
		_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t\n", cost, t.UnpricedTokens, t.Calls, t.Input, t.CacheRead, t.CacheWrite, t.Output, t.Total)
	}
	for _, t := range shown {
		for _, g := range groups {
			key := t.Keys[g]
			if key == "" {
				key = "(none)"
			}
			_, _ = fmt.Fprintf(w, "%s\t", key)
		}
		line(t)
	}
	var sum Total
	for _, t := range all {
		sum.CostUSD += t.CostUSD
		sum.UnpricedTokens += t.UnpricedTokens
		sum.Calls += t.Calls
		sum.Input += t.Input
		sum.CacheRead += t.CacheRead
		sum.CacheWrite += t.CacheWrite
		sum.Output += t.Output
		sum.Total += t.Total
	}
	_, _ = fmt.Fprintf(w, "TOTAL (all %d lines)\t%s", len(all), strings.Repeat("\t", len(groups)-1))
	line(sum)
	if err := w.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "Cost is an estimate at list prices, not the bill. Unpriced: %d tokens, not in the cost.\n", sum.UnpricedTokens)
	return err
}
