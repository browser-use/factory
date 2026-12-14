package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
)

// factoryIssueActor names the service, not a person, on writes from the CLI and the issue sync.
const factoryIssueActor = "frontdesk-service"

func issuesEnabled(home string) bool {
	if os.Getenv("FRONTDESK_ISSUES_ENABLED") == "1" {
		return true
	}
	_, err := os.Stat(filepath.Join(home, ".config", "frontdesk-service", "issues-enabled"))
	return err == nil
}

type issueCLI struct {
	ctx   context.Context
	db    *sql.DB
	store *issues.Store
	*flag.FlagSet
	out  io.Writer
	json bool
}

func runIssueCLI(ctx context.Context, home string, args []string, out io.Writer) error {
	if !issuesEnabled(home) {
		return errors.New("local Factory issues are disabled; set FRONTDESK_ISSUES_ENABLED=1 or touch ~/.config/frontdesk-service/issues-enabled")
	}
	command := strings.Join(args[:min(2, len(args))], " ")
	cmd, ok := map[string]struct {
		args, help string
		run        func(*issueCLI, []string) error
	}{
		"issues list":      {"", "List issues (Factory Issues tab): kept review findings and manual issues.", (*issueCLI).list},
		"issues get":       {"<issue-id>", "Show one issue: m:<n>, f:<n> or a manual issue number.", (*issueCLI).get},
		"issues create":    {"", "Create a todo issue; --title and --severity are required, --type sets its type.", (*issueCLI).create},
		"issues update":    {"<n>", "Edit manual issue m:<n>; only the flags given change, and an empty value (or --type none) clears a field.", (*issueCLI).update},
		"issues type":      {"<issue-id> <" + strings.Join(issues.IssueTypes, "|") + "|none>", "Set an issue's type (m:<n> or f:<finding id>); none clears it.", (*issueCLI).setType},
		"issues severity":  {"<issue-id> <" + strings.Join(issues.Severities, "|") + ">", "Set an issue's severity (m:<n> or f:<finding id>); a finding keeps the reviewer's as history.", (*issueCLI).severity},
		"issues status":    {"<issue-id> <" + strings.Join(issues.IssueStates[1:], "|") + ">", "Set an issue's status; done takes --ref, duplicate --ref <issue-id>, any status takes --note.", (*issueCLI).status},
		"issues label":     {"<issue-id> <label>", "Grade an issue (m:<n> or f:<finding id>); grades never change its status.", outcomeCommand(false, false)},
		"issues unlabel":   {"<issue-id>", "Clear an issue's grade.", outcomeCommand(false, true)},
		"findings label":   {"<review-id> <finding-id> <label>", "Label a finding: " + strings.Join(issues.FindingLabels, ", ") + "; fixed needs --ref.", outcomeCommand(true, false)},
		"findings unlabel": {"<review-id> <finding-id>", "Clear a finding's label.", outcomeCommand(true, true)},
	}[command]
	if !ok {
		return fmt.Errorf("unknown command %q; use issues <list|get|create|update|type|severity|status|label|unlabel> or findings <label|unlabel>", strings.Join(args, " "))
	}
	db, err := openTasksWriter(tasksDB(home))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	cli := issueCLI{ctx: ctx, db: db, store: issues.New(db, db), out: out, FlagSet: flag.NewFlagSet("factory "+command, flag.ContinueOnError)}
	cli.SetOutput(out)
	cli.BoolVar(&cli.json, "json", false, "print the API's JSON instead of a table")
	cli.String("url", cmp.Or(os.Getenv("FACTORY_URL"), dashboardAPI), "dashboard API base URL")
	cli.Usage = func() {
		_, _ = fmt.Fprintf(out, "Usage: factory %s %s [flags]\n%s\n\n", command, cmd.args, cmd.help)
		cli.PrintDefaults()
	}
	err = cmd.run(&cli, args[2:])
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func (cli *issueCLI) parse(args []string, want int) ([]string, error) {
	var pos []string
	for {
		if err := cli.Parse(args); err != nil {
			return nil, err
		}
		if cli.NArg() == 0 {
			break
		}
		pos, args = append(pos, cli.Arg(0)), cli.Args()[1:]
	}
	if len(pos) != want {
		cli.Usage()
		return nil, fmt.Errorf("expected %d argument(s), got %d", want, len(pos))
	}
	return pos, nil
}

func (cli *issueCLI) printJSON(value any) error {
	enc := json.NewEncoder(cli.out)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func issueCLIError(method, path string, err error) error {
	status, detail := issues.ErrorStatus(err)
	return fmt.Errorf("%s %s: %d %s", method, path, status, detail)
}

func checkIssueBody(method, path string, limit int, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return fmt.Errorf("%s %s: 413 Body must be at most %d KB", method, path, limit>>10)
	}
	return nil
}

func (cli *issueCLI) list(args []string) error {
	status := cli.String("status", "open", "open (leaves out backlog), closed, all or one status, e.g. backlog")
	severity := cli.String("severity", "all", "comma-separated "+strings.Join(issues.Severities, ",")+", or all; the UI opens on critical,high,medium")
	lane := cli.String("lane", "", "review lane or manual category, e.g. security")
	kind := cli.String("type", "all", strings.Join(issues.IssueTypes, ", ")+", none (no type set) or all")
	repo := cli.String("repo", "all", "owner/name, or all")
	text := cli.String("q", "", "text in title, summary, abuse, file, area or notes")
	limit := cli.Int("limit", 50, "rows per page")
	page := cli.Int("page", 1, "page number, counted in --limit rows")
	offset := cli.Int("offset", -1, "rows to skip; overrides --page")
	if _, err := cli.parse(args, 0); err != nil {
		return err
	}
	if *offset < 0 {
		*offset = (max(*page, 1) - 1) * *limit
	}
	query := url.Values{"status": {*status}, "limit": {strconv.Itoa(*limit)}, "offset": {strconv.Itoa(*offset)}, "lane": {*lane}, "q": {*text}}
	if *repo != "all" {
		query.Set("repo", *repo)
	}
	if *severity != "all" {
		query.Set("severity", *severity)
	}
	if !strings.EqualFold(*kind, "all") {
		query.Set("type", *kind)
	}
	list, err := cli.store.List(cli.ctx, query)
	if err != nil {
		return issueCLIError("GET", "/admin/issues", err)
	}
	if cli.json {
		return cli.printJSON(list)
	}
	rows := make([][]string, 0, len(list.Issues))
	for _, item := range list.Issues {
		rows = append(rows, []string{item.ID, item.State, item.Severity, cmp.Or(issueValue(item.Type), "-"), cmp.Or(issueValue(item.Lane), issueValue(item.Category)),
			issueValue(item.Repo), issueNumber(item.PR), issueOutcome(item.Outcome), shortIssueText(item.Title, 70)})
	}
	issueTable(cli.out, "ID\tSTATUS\tSEVERITY\tTYPE\tLANE\tREPO\tPR\tLABEL\tTITLE", rows)
	_, _ = fmt.Fprintf(cli.out, "%d of %d (%d open, %d backlog, %d closed)\n", len(list.Issues), list.Total, list.Counts["open"], list.Counts["backlog"], list.Counts["closed"])
	return nil
}

func (cli *issueCLI) get(args []string) error {
	pos, err := cli.parse(args, 1)
	if err != nil {
		return err
	}
	id := pos[0]
	if number, err := strconv.ParseInt(id, 10, 64); err == nil && number > 0 {
		id = "m:" + strconv.FormatInt(number, 10)
	}
	item, err := cli.lookup(id)
	return cli.showIssue(item, err)
}

func (cli *issueCLI) lookup(id string) (issues.Issue, error) {
	item, err := cli.store.Get(cli.ctx, id)
	if err != nil {
		if status, _ := issues.ErrorStatus(err); status == 404 {
			return issues.Issue{}, fmt.Errorf("issue %s not found", id)
		}
		return issues.Issue{}, issueCLIError("GET", "/admin/issues", err)
	}
	return item, nil
}

func (cli *issueCLI) issueFlags() {
	for _, field := range [][2]string{
		{"title", "title, at most 1000 characters"}, {"severity", strings.Join(issues.Severities, ", ")},
		{"summary", "what is wrong"}, {"abuse", "how it could be abused"}, {"area", "area, e.g. backend/go"},
		{"category", "category, e.g. security"}, {"repo", "owner/name"}, {"pr", "PR number"}, {"file", "repository path"},
		{"line", "line number"}, {"notes", "status or owner notes"},
	} {
		cli.String(field[0], "", field[1])
	}
}

func (cli *issueCLI) applyIssueFlags(body *issues.IssueBody) error {
	text := map[string]**string{"summary": &body.Summary, "abuse": &body.Abuse, "area": &body.Area, "category": &body.Category,
		"repo": &body.Repo, "file": &body.File, "notes": &body.Notes}
	numbers := map[string]**int64{"pr": &body.PR, "line": &body.Line}
	var err error
	cli.Visit(func(field *flag.Flag) {
		value := field.Value.String()
		switch {
		case field.Name == "title":
			body.Title = value
		case field.Name == "severity":
			body.Severity = value
		case text[field.Name] != nil:
			*text[field.Name] = issueOption(value)
		case numbers[field.Name] != nil:
			*numbers[field.Name] = nil
			if value != "" {
				number, parseErr := strconv.ParseInt(value, 10, 64)
				if parseErr != nil {
					err = fmt.Errorf("--%s must be an integer", field.Name)
				}
				*numbers[field.Name] = &number
			}
		}
	})
	return err
}

func issueType(kind string) (*string, error) {
	if kind == "" || strings.EqualFold(kind, "none") {
		return nil, nil
	}
	if !slices.Contains(issues.IssueTypes, strings.ToLower(kind)) {
		return nil, fmt.Errorf("--type must be none or one of %s, got %q", strings.Join(issues.IssueTypes, ", "), kind)
	}
	return &kind, nil
}

func (cli *issueCLI) create(args []string) error {
	cli.issueFlags()
	status := cli.String("status", "", "todo (default)")
	kind := cli.String("type", "", strings.Join(issues.IssueTypes, ", ")+"; left out or none, no type")
	task := cli.String("task", "", "the task that files the issue and works on it; the link keeps the issue cycle from starting another worker")
	if _, err := cli.parse(args, 0); err != nil {
		return err
	}
	if *task != "" {
		var linked string
		err := cli.db.QueryRowContext(cli.ctx, "SELECT COALESCE((SELECT issue FROM task_issue WHERE task_id = id), '') FROM tasks WHERE id = ?", *task).Scan(&linked)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("--task: no task %q", *task)
		case err != nil:
			return err
		}
		names, err := cli.db.QueryContext(cli.ctx, "SELECT id FROM tasks WHERE id = ?1 UNION ALL SELECT alias FROM aliases WHERE task_id = ?1", *task)
		if err != nil {
			return err
		}
		defer func() { _ = names.Close() }()
		for linked == "" && names.Next() {
			var name string
			if err := names.Scan(&name); err != nil {
				return err
			}
			if m := issueTaskName.FindStringSubmatch(name); m != nil {
				linked = m[1] + ":" + m[2] // a task named issue-m-<n> works on m:<n>, as issueLinks reads it
			}
		}
		if err := names.Err(); err != nil {
			return err
		}
		if linked != "" {
			return fmt.Errorf("--task: %s already works on %s, and a task links one issue", *task, linked)
		}
	}
	typ, err := issueType(*kind)
	if err != nil {
		return err
	}
	body := issues.IssueBody{Status: issueOption(*status), Type: typ}
	if err := cli.applyIssueFlags(&body); err != nil {
		return err
	}
	const method, path = "POST", "/admin/issues"
	if err := checkIssueBody(method, path, issues.IssueBodyLimit, body); err != nil {
		return err
	}
	item, err := cli.store.Save(cli.ctx, 0, body, factoryIssueActor)
	if err != nil {
		return issueCLIError(method, path, err)
	}
	if *task != "" {
		if _, err := cli.db.ExecContext(cli.ctx, linkIssueSQL, *task, item.ID, cloudRepo, factoryRepo); err != nil {
			return fmt.Errorf("created %s but did not link it to %s: %w", item.ID, *task, err)
		}
	}
	return cli.showIssue(item, nil)
}

func manualNumber(id string) (int64, error) {
	number, err := strconv.ParseInt(strings.TrimPrefix(id, "m:"), 10, 64)
	if err != nil || number < 1 {
		return 0, fmt.Errorf("manual issue id must be m:<n> or <n>, got %q", id)
	}
	return number, nil
}

func (cli *issueCLI) update(args []string) error {
	cli.issueFlags()
	kind := cli.String("type", "", strings.Join(issues.IssueTypes, ", ")+", or none to clear it")
	pos, err := cli.parse(args, 1)
	if err != nil {
		return err
	}
	number, err := manualNumber(pos[0])
	if err != nil {
		return err
	}
	typ, err := issueType(*kind)
	if err != nil {
		return err
	}
	typed, others := false, false
	cli.Visit(func(field *flag.Flag) {
		switch field.Name {
		case "type":
			typed = true
		case "json", "url":
		default:
			others = true
		}
	})
	numericID := strconv.FormatInt(number, 10)
	if typed && !others {
		return cli.showType("m:"+numericID, typ)
	}
	path := "/admin/issues/" + numericID
	var editErr error
	item, err := cli.store.UpdateManual(cli.ctx, number, func(body *issues.IssueBody) error {
		editErr = cli.applyIssueFlags(body)
		if editErr == nil {
			editErr = checkIssueBody("PUT", path, issues.IssueBodyLimit, body)
		}
		return editErr
	}, typed, typ)
	if editErr != nil {
		return editErr
	}
	if err != nil {
		if status, _ := issues.ErrorStatus(err); status == 404 {
			return fmt.Errorf("issue m:%s not found", numericID)
		}
		return issueCLIError("PUT", path, err)
	}
	return cli.showIssue(item, nil)
}

func (cli *issueCLI) setType(args []string) error {
	pos, err := cli.parse(args, 2)
	if err != nil {
		return err
	}
	var typ *string
	if !strings.EqualFold(pos[1], "none") {
		typ = issueOption(pos[1])
	}
	return cli.showType(pos[0], typ)
}

func (cli *issueCLI) showType(id string, typ *string) error {
	path := "/admin/issues/" + url.PathEscape(id) + "/type"
	if err := checkIssueBody("PUT", path, issues.ChangeBodyLimit, map[string]*string{"type": typ}); err != nil {
		return err
	}
	item, err := cli.store.SetType(cli.ctx, id, typ)
	if err != nil {
		return issueCLIError("PUT", path, err)
	}
	return cli.showIssue(item, nil)
}

func (cli *issueCLI) severity(args []string) error {
	pos, err := cli.parse(args, 2)
	if err != nil {
		return err
	}
	path := "/admin/issues/" + url.PathEscape(pos[0]) + "/severity"
	if err := checkIssueBody("PUT", path, issues.ChangeBodyLimit, map[string]string{"severity": pos[1]}); err != nil {
		return err
	}
	item, err := cli.store.SetSeverity(cli.ctx, pos[0], pos[1])
	if err != nil {
		return issueCLIError("PUT", path, err)
	}
	return cli.showIssue(item, nil)
}

// githubPull reads the repo and number of a GitHub pull request link.
var githubPull = regexp.MustCompile(`(?i)^https://github\.com/([\w.-]+/[\w.-]+)/pull/([0-9]+)(?:[/?#].*)?$`)

func (cli *issueCLI) status(args []string) error {
	ref := cli.String("ref", "", "PR or other https link for done; the duplicated issue id for duplicate")
	note := cli.String("note", "", "how it was handled, e.g. keys rotated")
	pos, err := cli.parse(args, 2)
	if err != nil {
		return err
	}
	path := "/admin/issues/" + url.PathEscape(pos[0]) + "/status"
	request := map[string]string{"status": pos[1]}
	if *ref != "" {
		request["ref"] = *ref
	}
	if *note != "" {
		request["note"] = *note
	}
	if err := checkIssueBody("PUT", path, issues.ChangeBodyLimit, request); err != nil {
		return err
	}
	if m := githubPull.FindStringSubmatch(*ref); m != nil && pos[1] == "done" {
		n, _ := strconv.Atoi(m[2])
		pr, linked, err := (&store{db: cli.db}).linkedPR(cli.ctx, strings.ToLower(m[1]), n)
		if err != nil {
			return err
		}
		if linked && !pr.finished() {
			return fmt.Errorf("not in production yet: %s#%d is %s and not deployed; the issue sync sets done once it is live", m[1], n, pr.State)
		}
	}
	item, err := cli.store.SetState(cli.ctx, pos[0], issues.StateBody{Status: pos[1], Ref: issueOption(*ref), Note: issueOption(*note)}, factoryIssueActor)
	if err != nil {
		return issueCLIError("PUT", path, err)
	}
	return cli.showIssue(item, nil)
}

func outcomeCommand(finding, clear bool) func(*issueCLI, []string) error {
	return func(cli *issueCLI, args []string) error {
		return cli.changeOutcome(args, finding, clear)
	}
}

func (cli *issueCLI) changeOutcome(args []string, finding, clear bool) error {
	want := 1
	if finding {
		want++
	}
	var body *issues.OutcomeBody
	var ref, note *string
	method := "DELETE"
	if !clear {
		want++
		method = "PUT"
		ref = cli.String("ref", "", "https URL of the PR or issue behind the label")
		note = cli.String("note", "", "free-text note, at most 1024 bytes")
	}
	pos, err := cli.parse(args, want)
	if err != nil {
		return err
	}
	if !clear {
		body = &issues.OutcomeBody{Label: pos[want-1], Ref: issueOption(*ref), Note: issueOption(*note)}
	}
	var path string
	var bodyErr error
	checkBody := func(route string) error {
		path = route
		if body != nil {
			bodyErr = checkIssueBody(method, path, issues.ChangeBodyLimit, body)
		}
		return bodyErr
	}
	var outcome issues.Outcome
	switch {
	case finding:
		number, parseErr := strconv.ParseInt(pos[1], 10, 64)
		if parseErr != nil || number < 1 {
			return fmt.Errorf("finding id must be a positive integer, got %q", pos[1])
		}
		if err := checkBody(findingOutcomePath(pos[0], number)); err != nil {
			return err
		}
		outcome, err = cli.store.ChangeFindingOutcome(cli.ctx, pos[0], number, body, factoryIssueActor)
	case strings.HasPrefix(pos[0], "f:"):
		outcome, err = cli.store.ChangeListedFindingOutcome(cli.ctx, pos[0], func(review string, number int64) (*issues.OutcomeBody, error) {
			return body, checkBody(findingOutcomePath(review, number))
		}, factoryIssueActor)
		if bodyErr != nil {
			return bodyErr
		}
		if err != nil && path == "" {
			if status, _ := issues.ErrorStatus(err); status == 404 {
				return fmt.Errorf("issue %s not found", pos[0])
			}
			return issueCLIError("GET", "/admin/issues", err)
		}
	default:
		number, parseErr := manualNumber(pos[0])
		if parseErr != nil {
			return parseErr
		}
		if err := checkBody("/admin/issues/" + strconv.FormatInt(number, 10) + "/outcome"); err != nil {
			return err
		}
		outcome, err = cli.store.ChangeManualOutcome(cli.ctx, number, body, factoryIssueActor)
	}
	if err != nil {
		return issueCLIError(method, path, err)
	}
	if clear {
		text := "label cleared"
		if cli.json {
			text = `{"cleared": true}`
		}
		_, err := fmt.Fprintln(cli.out, text)
		return err
	}
	if cli.json {
		return cli.printJSON(outcome)
	}
	_, _ = fmt.Fprintf(cli.out, "labelled %s by %s\n", outcome.Label, issueValue(outcome.By))
	return nil
}

func findingOutcomePath(review string, finding int64) string {
	return "/admin/reviews/" + url.PathEscape(review) + "/findings/" + strconv.FormatInt(finding, 10) + "/outcome"
}

func issueTable(out io.Writer, header string, rows [][]string) {
	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(writer, header)
	for _, row := range rows {
		_, _ = fmt.Fprintln(writer, strings.Join(row, "\t"))
	}
	_ = writer.Flush()
}

func (cli *issueCLI) showIssue(item issues.Issue, err error) error {
	if err != nil {
		return err
	}
	if cli.json {
		return cli.printJSON(item)
	}
	issueTable(cli.out, "FIELD\tVALUE", [][]string{
		{"id", item.ID}, {"status", item.State}, {"status ref", issueValue(item.StateRef)}, {"status note", shortIssueText(issueValue(item.StateNote), 100)},
		{"severity", item.Severity}, {"type", issueValue(item.Type)}, {"title", item.Title}, {"summary", shortIssueText(issueValue(item.Summary), 100)},
		{"category", issueValue(item.Category)}, {"area", issueValue(item.Area)}, {"repo", issueValue(item.Repo)}, {"pr", issueNumber(item.PR)},
		{"file", issueValue(item.File)}, {"line", issueNumber(item.Line)}, {"notes", shortIssueText(issueValue(item.Notes), 100)}, {"label", issueOutcome(item.Outcome)},
	})
	return nil
}

func issueValue(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

func issueOption(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func issueNumber(number *int64) string {
	if number == nil {
		return ""
	}
	return strconv.FormatInt(*number, 10)
}

func issueOutcome(outcome *issues.Outcome) string {
	if outcome == nil {
		return ""
	}
	if outcome.Ref != nil {
		return outcome.Label + " " + *outcome.Ref
	}
	return outcome.Label
}

func shortIssueText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
