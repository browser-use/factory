package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/internal/alertchoice"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/metrics"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/exevms"
	ghplugin "github.com/browser-use/factory/jobs/frontdesk-service/plugins/github"
)

var _ factory.Host = pluginHost{}

type pluginHost struct {
	githubProjects    string
	githubCheckout    string
	githubMainRef     string
	githubFilesClient *github
	githubFilesRepos  map[string]bool
	githubRefresh     func()
	githubCount       *RequestCount
	stateDir          string
	jobsDir           string
	metricsClient     *http.Client
	metricsBase       string
	path              string
	source            string
	report            func(context.Context, string, string, string) error
	deliverMessage    func(context.Context, factory.InboundMessage) (bool, error)
	home              string
	store             *store
	tracker           *tracker
	stream            string
	recordFile        string
	recordRecipient   string
	say               slackSay
	recipientExists   func(string) bool
	notify            func()
	spendApproval     func(context.Context, string, string) (bool, error)
	releaseApproval   func(context.Context, string, string) error
	transitionReview  func(context.Context, string) (string, bool, error)
	cardBlobs         blobStore
	cardErrors        io.Writer
}

func (host pluginHost) Metrics(ctx context.Context, query factory.MetricsQuery) (map[string]float64, error) {
	if host.metricsClient == nil {
		return nil, errors.New("metrics reads are not granted to this plugin")
	}
	return metrics.Vector(ctx, host.metricsClient, host.metricsBase, query.Expression, query.Label)
}

func (host pluginHost) PermanentSessions() (map[string]bool, error) {
	return permanentSessions(filepath.Join(host.home, "factory-live", "jobs", "watchdog", "watchdog"))
}

func (host pluginHost) TaskNames(ctx context.Context) (map[string]string, error) {
	return host.store.usageTaskNames(ctx)
}

func (host pluginHost) ListMachines(ctx context.Context) ([]factory.Machine, error) {
	cfg := exeVMConfig(host.home)
	inventory, err := exevms.ListVMs(ctx, cfg.InventorySSH)
	if err != nil {
		return nil, err
	}
	machines := make([]factory.Machine, 0, len(inventory))
	for _, vm := range inventory {
		machine := factory.Machine{Name: vm.Name, Comment: vm.Comment, Permanent: cfg.IsPermanent(vm.Name)}
		if vm.Name != cfg.LocalVM {
			machine.Host = cfg.HostName(vm.Name)
		}
		machines = append(machines, machine)
	}
	return machines, nil
}

func (host pluginHost) TaskAreas(ctx context.Context) (map[string]string, error) {
	return host.store.taskAreas(ctx)
}

func (host pluginHost) TaskHistory(ctx context.Context, name string, now time.Time) (factory.TaskHistory, error) {
	return host.store.vmFacts(ctx, name, now)
}

func (host pluginHost) ListTasks(ctx context.Context) ([]factory.TaskSummary, error) {
	snapshot, err := host.store.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	tasks := make([]factory.TaskSummary, 0, len(snapshot.Tasks))
	for _, task := range snapshot.Tasks {
		tasks = append(tasks, factory.TaskSummary{
			ID: task.ID, Area: task.Area, Session: task.Session, Closed: task.closed != "", UpdatedAt: task.Updated,
			Running: task.State == "running", Blocked: task.State == "blocked", WaitingForReply: task.Thread == "waiting",
		})
	}
	return tasks, nil
}

func (host pluginHost) OpenCardsByTask(ctx context.Context) map[string]factory.OpenTaskCard {
	cards := host.store.openCardsByTask(ctx)
	result := make(map[string]factory.OpenTaskCard, len(cards))
	for task, card := range cards {
		result[task] = factory.OpenTaskCard{ID: card.ID, Title: card.Title, Note: card.Text}
	}
	return result
}

func (host pluginHost) TaskForPR(ctx context.Context, repo string, number int) (string, string, error) {
	return host.store.prTask(ctx, repo, number)
}

func (host pluginHost) TaskExists(ctx context.Context, id string) (bool, error) {
	_, err := host.store.task(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (host pluginHost) TaskDone(ctx context.Context, id string, since time.Time) (exists, done bool, err error) {
	err = host.store.db.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM tasks WHERE id = ?1),
		EXISTS (SELECT 1 FROM task_closed WHERE task_id = ?1)
			OR EXISTS (SELECT 1 FROM events WHERE task_id = ?1 AND kind IN ('done', 'cancelled') AND at > ?2)`,
		id, since.Add(-5*time.Minute).UTC().Format(timeFormat)).Scan(&exists, &done)
	return exists, done, err
}

func (host pluginHost) LinkWorkerPullRequest(ctx context.Context, task, session string, pr factory.PullRequest) error {
	return host.store.linkWorkerPR(ctx, host.tracker, task, session, prKey{pr.Repo, pr.Number})
}

func (host pluginHost) EnqueuePullRequest(pr factory.PullRequest) {
	host.tracker.enqueue(prKey{pr.Repo, pr.Number})
}

func (host pluginHost) SchedulePullRequestSweep(repo, revision string) {
	host.tracker.sweepSoon(repo, revision)
}

func (host pluginHost) PullRequestSnapshotCursor(ctx context.Context, repo string, initial time.Time) (time.Time, error) {
	return host.store.sideCursor(ctx, repo, initial)
}

func (host pluginHost) SavePullRequestSnapshots(ctx context.Context, repo string, through time.Time, snapshots []factory.PullRequestSnapshot) error {
	prs := make([]PRSide, 0, len(snapshots))
	for _, snapshot := range snapshots {
		prs = append(prs, PRSide{Repo: snapshot.PR.Repo, PR: snapshot.PR.Number, Title: snapshot.Title, URL: snapshot.URL,
			MergedAt: snapshot.MergedAt.UTC().Format(time.RFC3339), Product: slices.Contains(snapshot.Groups, ghplugin.ProductGroup),
			Factory: slices.Contains(snapshot.Groups, ghplugin.FactoryGroup)})
	}
	return host.store.savePRSides(ctx, repo, through, prs)
}

func (pluginHost) ListWorkers(ctx context.Context) ([]factory.WorkerSession, error) {
	agents, err := readAgentsNow(ctx)
	if err != nil {
		return nil, err
	}
	workers := make([]factory.WorkerSession, 0, len(agents))
	for _, agent := range agents {
		workers = append(workers, factory.WorkerSession{ID: agent.ID, Name: agent.Name, Kind: agent.Kind, Status: agent.Status,
			State: agent.State, Cwd: agent.Cwd, SessionID: agent.SessionID, PID: agent.PID, StartedAt: agent.StartedAt})
	}
	return workers, nil
}

func (host pluginHost) SendSessionMessage(ctx context.Context, session, text string) error {
	return sendToSession(ctx, filepath.Join(host.home, "software-factory"), session, text)
}

func (host pluginHost) StartBackgroundSession(ctx context.Context, session factory.BackgroundSession) (factory.SessionStart, error) {
	if err := sessionHold(); err != nil {
		if errors.Is(err, errMemoryHeld) {
			return factory.SessionStart{Held: true}, nil
		}
		return factory.SessionStart{}, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--bg", "--permission-mode", "bypassPermissions", //nolint:gosec // Core sets the executable and options; the plugin supplies the name and prompt.
		"--settings", workerSettings(host.home), "-n", session.Name, session.Prompt)
	cmd.Dir = filepath.Join(host.home, "software-factory")
	if out, err := cmd.CombinedOutput(); err != nil {
		return factory.SessionStart{}, fmt.Errorf("%w: %s", err, trimTo(string(out), 200))
	}
	return factory.SessionStart{}, nil
}

func (host pluginHost) TaskSegments(ctx context.Context, areas map[string]string) (map[string]string, error) {
	prs, err := host.store.prAreasByTask(ctx)
	if err != nil {
		return nil, err
	}
	segments := make(map[string]string, len(areas)+len(prs)+1)
	for task, area := range areas {
		segments[task] = segmentOf(area, prs[task])
	}
	for task, links := range prs {
		if _, known := areas[task]; !known {
			segments[task] = segmentOf("", links)
		}
	}
	segments[""] = segmentOf("", nil)
	return segments, nil
}

func (host pluginHost) ReadApprovalStatement(ctx context.Context, id string) (json.RawMessage, error) {
	line, err := host.store.ledgerGet(ctx, id)
	statement, _ := line["approval_statement"].(map[string]any)
	if err != nil || statement == nil {
		return nil, err
	}
	return json.Marshal(statement)
}

func (host pluginHost) SpendApproval(ctx context.Context, id, requestID string) (bool, error) {
	if host.spendApproval == nil {
		return false, errors.New("no approval spend policy configured")
	}
	return host.spendApproval(ctx, id, requestID)
}

func (host pluginHost) ReleaseApproval(ctx context.Context, id, requestID string) error {
	if host.releaseApproval == nil {
		return errors.New("no approval release policy configured")
	}
	return host.releaseApproval(ctx, id, requestID)
}

func (host pluginHost) RecipientExists(recipient string) bool {
	return host.recipientExists != nil && host.recipientExists(recipient)
}

func (host pluginHost) MessageExists(ctx context.Context, id string) (bool, error) {
	rows, err := host.store.messagesWhere(ctx, "id = ?", id)
	return len(rows) > 0, err
}

func (host pluginHost) AppendMessage(ctx context.Context, message factory.InboxMessage) error {
	line := InboxLine{ID: message.ID, At: message.At, Sender: message.Sender, Text: message.Text}
	if message.ReplyTo != "" {
		line.Crosstalk = &CrosstalkRef{Agent: message.ReplyAgent, Message: message.ReplyTo}
	}
	if err := host.store.addMessage(ctx, message.Recipient, line); err != nil {
		return err
	}
	if host.notify != nil {
		host.notify()
	}
	return nil
}

func (host pluginHost) ReadRecords(ctx context.Context) ([][]byte, error) {
	if host.stream == "" {
		return nil, errors.New("no record stream configured")
	}
	return host.store.records(ctx, host.stream)
}

func (host pluginHost) AppendRecord(ctx context.Context, record []byte) error {
	if host.recordFile != "" {
		if err := appendLine(host.recordFile, slices.Clone(record)); err != nil {
			return fmt.Errorf("tell %s: %w", host.recordRecipient, err)
		}
		return nil
	}
	if host.stream == "" {
		return errors.New("no record stream configured")
	}
	return host.store.appendRecord(ctx, host.stream, json.RawMessage(record))
}

func (host pluginHost) MatchApprovals(ctx context.Context, queries []factory.ApprovalQuery) ([]factory.ApprovalMatch, error) {
	lines, err := host.store.ledgerRead(ctx)
	if err != nil {
		return nil, err
	}
	state := newLedgerMatchState(lines)
	matches := make([]factory.ApprovalMatch, len(queries))
	for index, query := range queries {
		if exact := query.ExactScope; exact != nil {
			scope := map[string]any{"kind": exact.Kind}
			if query.Feature != "" {
				scope["feature"] = query.Feature
			}
			if exact.Choice != "" {
				scope["choice"] = exact.Choice
			}
			if exact.Project != "" {
				scope["project"] = exact.Project
			}
			if exact.Standing {
				scope["standing"] = true
			}
			for _, line := range state.matchLedgerLines(lines, scope, time.Now) {
				have, _ := line["scope"].(map[string]any)
				actor, _ := line["sender"].(string)
				if (query.ID != "" && line["id"] != query.ID) || (query.Card != "" && line["slack_ts"] != query.Card) ||
					!slices.Contains(exact.Actors, actor) || narrower(have, scope, exact.Annotations) {
					continue
				}
				id, _ := line["id"].(string)
				matches[index] = approvalMatch(id, line)
				break
			}
			continue
		}
		if proof := query.Proof; proof != nil {
			if query.ID == "" {
				continue
			}
			scope := map[string]any{"kind": "feature", "feature": query.Feature, "choice": proof.Choice}
			for _, line := range state.matchLedgerLines(lines, scope, time.Now) {
				actor, _ := line["sender"].(string)
				if line["id"] == query.ID && line["slack_ts"] == query.Card && slices.Contains(proof.Actors, actor) {
					matches[index] = approvalMatch(query.ID, line)
					break
				}
			}
			continue
		}
		if query.ID != "" {
			scope := map[string]any{"kind": "feature", "feature": query.Feature}
			if query.Card != "" {
				scope["card"] = query.Card
			}
			for _, line := range state.matchLedgerLines(lines, scope, time.Now) {
				if line["id"] != query.ID {
					continue
				}
				matches[index] = approvalMatch(query.ID, line)
			}
			continue
		}
		for _, line := range lines {
			scope, _ := line["scope"].(map[string]any)
			id, ok := line["id"].(string)
			if ok && scope["kind"] == "feature" && scope["feature"] == query.Feature &&
				state.eligible(line, time.Now) &&
				(query.Card == "" || line["slack_ts"] == query.Card || scope["card"] == query.Card) {
				matches[index] = factory.ApprovalMatch{ID: id, Found: true}
				break
			}
		}
	}
	return matches, nil
}

func approvalMatch(id string, line map[string]any) factory.ApprovalMatch {
	scope, _ := line["scope"].(map[string]any)
	actor, _ := line["sender"].(string)
	card, _ := line["slack_ts"].(string)
	choice, _ := scope["choice"].(string)
	return factory.ApprovalMatch{ID: id, Found: true, Actor: actor, Card: card, Choice: choice, Standing: standingApproval(line)}
}

func (host pluginHost) ListApprovalEvidence(ctx context.Context) ([]factory.ApprovalEvidence, error) {
	lines, err := host.store.ledgerRead(ctx)
	if err != nil {
		return nil, err
	}
	state := newLedgerMatchState(lines)
	var evidence []factory.ApprovalEvidence
	for _, line := range lines {
		scope, _ := line["scope"].(map[string]any)
		if scope == nil || !state.scopeUsable(line) {
			continue
		}
		entry := factory.ApprovalEvidence{ScopedStanding: scope["standing"] == true, Standing: standingApproval(line)}
		entry.ID, _ = line["id"].(string)
		entry.Actor, _ = line["sender"].(string)
		entry.Card, _ = line["slack_ts"].(string)
		entry.Kind, _ = scope["kind"].(string)
		entry.Feature, _ = scope["feature"].(string)
		if expiry := line["expires"]; expiry != nil {
			value, _ := expiry.(string)
			at, _ := time.Parse(time.RFC3339, value)
			entry.ExpiresAt = &at
		}
		_, shared := line["shared_by"]
		entry.Available = !shared && state.unused(line)
		for key, value := range scope {
			switch key {
			case "kind", "standing":
				continue
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			if entry.Conditions == nil {
				entry.Conditions = make(map[string]json.RawMessage)
			}
			entry.Conditions[key] = raw
		}
		evidence = append(evidence, entry)
	}
	return evidence, nil
}

func (host pluginHost) AppendDeskReply(ctx context.Context, desk, text string, at time.Time) error {
	_, err := host.store.addSay(ctx, desk, text, at)
	return err
}

func (host pluginHost) TaskHasPR(ctx context.Context, task string, pr factory.PullRequest) (bool, error) {
	var linked bool
	err := host.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM prs WHERE task_id = ? AND repo = ? COLLATE NOCASE AND number = ?)`,
		task, pr.Repo, pr.Number).Scan(&linked)
	return linked, err
}

func (host pluginHost) ListPullRequestSnapshots(ctx context.Context, since time.Time) ([]factory.PullRequestSnapshot, error) {
	rows, err := host.store.prSides(ctx, since)
	if err != nil {
		return nil, err
	}
	var snapshots []factory.PullRequestSnapshot
	for _, row := range rows {
		merged, err := time.Parse(time.RFC3339, row.MergedAt)
		if err != nil {
			continue
		}
		var groups []string
		if row.Product {
			groups = append(groups, segmentProduct)
		}
		if row.Factory {
			groups = append(groups, segmentFactory)
		}
		snapshots = append(snapshots, factory.PullRequestSnapshot{
			PR: factory.PullRequest{Repo: row.Repo, Number: row.PR}, Title: row.Title, URL: row.URL, MergedAt: merged, Groups: groups,
		})
	}
	return snapshots, nil
}

func comparePullRequests(left, right factory.PullRequest) int {
	return cmp.Or(strings.Compare(left.Repo, right.Repo), cmp.Compare(left.Number, right.Number))
}

func (host pluginHost) ListMergedPullRequestTasks(ctx context.Context) ([]factory.PullRequestTask, error) {
	tasks, err := host.store.mergedPRTasks(ctx)
	if err != nil {
		return nil, err
	}
	var result []factory.PullRequestTask
	for key, task := range tasks {
		result = append(result, factory.PullRequestTask{PR: factory.PullRequest{Repo: key.repo, Number: key.n}, Task: task})
	}
	slices.SortFunc(result, func(left, right factory.PullRequestTask) int { return comparePullRequests(left.PR, right.PR) })
	return result, nil
}

func (host pluginHost) ListTaskIssueIDs(ctx context.Context) (map[string]string, error) {
	links, err := host.store.issueLinks(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string, len(links))
	for _, link := range links {
		if _, ok := result[link.task]; !ok {
			result[link.task] = link.issue
		}
	}
	return result, nil
}

func (host pluginHost) ListPullRequestProgress(ctx context.Context) ([]factory.PullRequestProgress, error) {
	progress, err := host.store.prEvents(ctx)
	if err != nil {
		return nil, err
	}
	var result []factory.PullRequestProgress
	for _, entry := range progress {
		result = append(result, entry)
	}
	slices.SortFunc(result, func(left, right factory.PullRequestProgress) int { return comparePullRequests(left.PR, right.PR) })
	return result, nil
}

func (host pluginHost) PullRequestDeployed(ctx context.Context, pr factory.PullRequest) (bool, error) {
	var step string
	err := host.store.db.QueryRowContext(ctx, "SELECT step FROM prs WHERE repo = ? AND number = ? AND state = 'merged'", pr.Repo, pr.Number).Scan(&step)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && step == "deployed", err
}

func (host pluginHost) PostCard(_ context.Context, card factory.CardPost) (factory.CardResult, error) {
	return postPluginCard(*newAsker(storeRegistrations(host.store), host.home, io.Discard, host.cardErrors), card) //nolint:contextcheck // The card workflow uses its own per-operation timeouts.
}

func postPluginCard(ask asker, card factory.CardPost) (factory.CardResult, error) {
	var out, errs bytes.Buffer
	ask.out = &out
	if ask.errOut == nil {
		ask.errOut = &errs
	}
	var args []string
	if card.NeedsAnswer {
		args = []string{"--why", card.Reason}
		if card.Keep {
			args = append(args, "--keep")
		}
		if card.Passkey {
			args = append(args, "--passkey")
		}
		args = append(args, "--task", card.Task, "--title", card.Title, "--quote", card.Quote,
			"--recommend", card.Recommendation, card.Rationale, card.Feature, card.Note)
	} else {
		args = []string{"--fyi"}
		if !card.Critical || card.Task != "" {
			args = append(args, "--task", card.Task)
		}
		args = append(args, card.Feature, card.Note)
	}
	if card.Critical {
		args = append([]string{"--critical"}, args...)
	}
	err := ask.ask(args)
	return factory.CardResult{TS: strings.TrimSpace(out.String()), Diagnostics: errs.Bytes()}, err
}

func (host pluginHost) SendThreadMessage(ctx context.Context, message factory.ThreadMessage) (string, error) {
	return host.store.threadPost(ctx, host.say, message.Recipient, message.User, message.Destination, message.Text, message.At)
}

func (host pluginHost) ArtifactsHavePreviews(ctx context.Context, ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	st, err := openHomeStoreReadOnly(ctx, host.home)
	if err != nil {
		return false
	}
	defer func() { _ = st.close() }()
	for _, id := range ids {
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, ok := st.linkPreview(read, id)
		cancel()
		if !ok {
			return false
		}
	}
	return true
}

func (pluginHost) WorkerSessionNames(ctx context.Context) map[string]string {
	agents, err := readAgents(ctx)
	out := map[string]string{}
	if err == nil {
		for _, agent := range agents {
			if agent.SessionID != "" && agent.Name != "" {
				out[agent.SessionID] = agent.Name
			}
		}
	}
	return out
}

func (host pluginHost) RaiseQuietAlert(ctx context.Context, key string, alert factory.Alert) bool {
	choose := alertchoice.QuietOnceClosed(key)
	return raiseChosen(ctx, host.path, host.source, func(all []Alert) string { return choose(alertViews(all)) }, alert.Title, alert.Cause, alert.Link)
}

func (host pluginHost) ListOpenAlerts(ctx context.Context) ([]factory.OpenAlert, error) {
	all, err := latestAlerts(ctx, host.path)
	var open []factory.OpenAlert
	for _, alert := range openAlerts(all) {
		open = append(open, factory.OpenAlert{ID: alert.ID, Key: alert.Key, Source: alert.Source, Title: alert.Title, HasResult: alert.Result != ""})
	}
	return open, err
}

func (host pluginHost) ListAlertStates(ctx context.Context) ([]factory.AlertState, error) {
	all, err := latestAlerts(ctx, host.path)
	open := make(map[string]bool)
	for _, alert := range openAlerts(all) {
		open[alert.ID] = true
	}
	states := make([]factory.AlertState, 0, len(all))
	for _, alert := range all {
		state := factory.AlertState{Key: alert.Key, RaisedAt: alert.RaisedAt, Open: open[alert.ID]}
		if alert.ClearedAt == nil && alert.Result != "" {
			state.InvestigationWithFinding = alert.Task
		}
		if alert.ClearedAt != nil && alert.Result != "" {
			state.ClearedAt, state.Finding, state.Cause = alert.ClearedAt, alert.Result, alert.Cause
		}
		states = append(states, state)
	}
	return states, err
}

func (host pluginHost) RaiseCheckedAlert(ctx context.Context, alert factory.CheckedAlert) error {
	if host.stateDir != "" && len(alert.CheckArgs) >= 2 && alert.CheckArgs[0] == "fresh" {
		path, err := host.statePath(alert.CheckArgs[1])
		if err != nil {
			return err
		}
		alert.CheckArgs = slices.Clone(alert.CheckArgs)
		alert.CheckArgs[1] = path
	}
	args := []string{"raise", "--key", alert.Key, "--source", host.source, "--title", alert.Title, "--cause", alert.Cause,
		"--check", alertCheckCommand(alert.CheckArgs...)}
	for _, link := range alert.Links {
		args = append(args, "--link", link)
	}
	if alert.LogFile != "" {
		args = append(args, "--log", alert.LogFile)
	}
	return runAlertCommand(ctx, host.path, args, io.Discard)
}

func (host pluginHost) RaiseInvestigationAlert(ctx context.Context, alert factory.InvestigationAlert) (factory.AlertDisposition, error) {
	var check string
	if len(alert.CheckArgs) != 0 {
		check = alertCheckCommand(alert.CheckArgs...)
	}
	return alertPolicy.RaiseInvestigation(ctx, host.path, host.source, check, alert)
}

func (host pluginHost) Report(ctx context.Context, title, body, tag string) error {
	if host.report == nil {
		return errors.New("no report task configured")
	}
	return host.report(ctx, title, body, tag)
}

func (host pluginHost) DeliverMessage(ctx context.Context, message factory.InboundMessage) (bool, error) {
	if host.deliverMessage == nil {
		return false, errors.New("no message delivery configured")
	}
	return host.deliverMessage(ctx, message)
}

func (host pluginHost) GitHubRefreshCheckout(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if host.githubRefresh == nil {
		return errors.New("GitHub checkout refresh is not configured")
	}
	host.githubRefresh()
	return nil
}

func (host pluginHost) GitHubRequestReport(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if host.githubCount == nil {
		return "", errors.New("GitHub request counter is not configured")
	}
	return host.githubCount.Report(), nil
}

// githubPullRequestFiles lists the changed files; truncated is true when the pull request has more than the 300 the API returns.
func githubPullRequestFiles(g *github, ctx context.Context, repo string, n int) (names []string, truncated bool, err error) {
	for page := 1; page <= 3; page++ {
		var batch []struct {
			Name string `json:"filename"`
		}
		if err := g.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=%d", repo, n, page), &batch); err != nil {
			return nil, false, err
		}
		if len(batch) > 100 {
			return nil, false, errors.New("GitHub file page exceeds limit")
		}
		for _, f := range batch {
			names = append(names, f.Name)
		}
		if len(batch) < 100 {
			return names, false, nil
		}
	}
	return names, true, nil
}

func (host pluginHost) GitHubPullRequestFiles(ctx context.Context, repo string, number int) ([]string, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if host.githubFilesClient == nil || host.githubFilesRepos == nil {
		return nil, false, errors.New("GitHub pull request file reads are not configured")
	}
	if len(repo) > 255 || !host.githubFilesRepos[repo] || number <= 0 {
		return nil, false, errors.New("invalid GitHub pull request")
	}
	return githubPullRequestFiles(host.githubFilesClient, ctx, repo, number)
}

func (host pluginHost) GitHubMergedPullRequests(ctx context.Context, repo string, from, to time.Time, page int) ([]factory.GitHubMergedPullRequest, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if host.githubFilesClient == nil || host.githubFilesRepos == nil {
		return nil, false, errors.New("GitHub merged pull request reads are not configured")
	}
	if len(repo) > 255 || !host.githubFilesRepos[repo] || to.Before(from) || to.Sub(from) > 3*24*time.Hour || page < 1 || page > 10 {
		return nil, false, errors.New("invalid GitHub merged pull request search")
	}
	q := url.QueryEscape(fmt.Sprintf("repo:%s is:pr is:merged merged:%s..%s", repo, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339)))
	var out []factory.GitHubMergedPullRequest
	var res struct {
		Total      int  `json:"total_count"`
		Incomplete bool `json:"incomplete_results"`
		Items      []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
			URL    string `json:"html_url"`
			PR     struct {
				MergedAt *time.Time `json:"merged_at"`
			} `json:"pull_request"`
		} `json:"items"`
	}
	if err := host.githubFilesClient.Search(ctx, fmt.Sprintf("/search/issues?q=%s&per_page=100&page=%d", q, page), &res); err != nil {
		return nil, false, err
	}
	if res.Incomplete || res.Total > 1000 || len(res.Items) > 100 {
		return nil, false, fmt.Errorf("the search listed %d merges from %s to %s only in part", res.Total, from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	for _, n := range res.Items {
		if n.Number == 0 || n.PR.MergedAt == nil {
			continue
		}
		out = append(out, factory.GitHubMergedPullRequest{Number: n.Number, Title: n.Title, URL: n.URL, MergedAt: *n.PR.MergedAt})
	}
	return out, len(res.Items) == 100 && page*100 < res.Total, nil
}
