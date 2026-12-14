package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type cardRuleReport struct {
	Stage         string         `json:"stage"`
	Since         time.Time      `json:"since"`
	Questions     questionReport `json:"questions"`
	OpenCards     openCardReport `json:"open_cards"`
	QuestionLines int            `json:"question_lines"`
	ChatAnswers   int            `json:"chat_answers"`
}

type questionReport struct {
	Total    int                      `json:"total"`
	Carded   int                      `json:"carded"`
	Uncarded int                      `json:"uncarded"`
	ByDesk   map[string]questionCount `json:"by_desk"`
	Recent   []questionRow            `json:"recent"`
}

type questionCount struct {
	Total    int `json:"total"`
	Uncarded int `json:"uncarded"`
}

type questionRow struct {
	Desk     string `json:"desk"`
	Task     string `json:"task"`
	At       string `json:"at"`
	Question string `json:"question"`
	Carded   bool   `json:"carded"`
}

type openCardReport struct {
	ByDesk map[string]int `json:"by_desk"`
	Idle7d int            `json:"idle_7d"`
}

func (s *server) cardRuleReport(ctx context.Context, now time.Time, window time.Duration) (cardRuleReport, error) {
	report := cardRuleReport{
		Stage: cardRuleStage(s.cfg.home), Since: now.Add(-window).UTC(),
		Questions: questionReport{ByDesk: map[string]questionCount{}, Recent: []questionRow{}},
		OpenCards: openCardReport{ByDesk: map[string]int{}},
	}
	tx, err := s.cfg.store.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := report.Questions.read(ctx, tx, report.Since); err != nil {
		return report, err
	}
	if err := report.OpenCards.read(ctx, tx, now); err != nil {
		return report, err
	}
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM messages WHERE json_extract(line, '$.sender') = ?3
			AND json_extract(line, '$.text') GLOB 'Your reply * with no card. Post it now with frontdesk-service ask (skill front-desk, Cards and answers).'
			AND julianday(json_extract(line, '$.at')) BETWEEN julianday(?1) AND julianday(?2)),
		(SELECT COUNT(*) FROM cards WHERE chat_answer IS NOT NULL AND answered_at BETWEEN ?1 AND ?2)`, report.Since.Format(timeFormat), now.UTC().Format(timeFormat), deskLinesSender).
		Scan(&report.QuestionLines, &report.ChatAnswers)
	return report, err
}

const reportedQuestions = `WITH questions AS (
	SELECT q.*, EXISTS (
		SELECT 1 FROM cards c
		LEFT JOIN aliases ca ON ca.alias = c.task
		LEFT JOIN task_askers t ON t.task_id = COALESCE(ca.task_id, c.task)
		WHERE (c.ts = q.card OR c.posted_at BETWEEN
			strftime('%Y-%m-%dT%H:%M:%S', substr(q.at, 1, 19), '-15 minutes') || substr(q.at, 20)
			AND COALESCE(?2, strftime('%Y-%m-%dT%H:%M:%S', substr(q.at, 1, 19), '+2 minutes') || substr(q.at, 20)))
			AND ((q.task = '' AND t.asker = q.desk) OR (q.task != '' AND COALESCE(ca.task_id, c.task) = COALESCE(qa.task_id, q.task)))
	) AS carded
	FROM chat_questions q
	LEFT JOIN aliases qa ON qa.alias = q.task
	WHERE q.at >= ?1
) `

func (q *questionReport) read(ctx context.Context, tx *sql.Tx, since time.Time) error {
	after := since.Format(timeFormat)
	rows, err := tx.QueryContext(ctx, reportedQuestions+`SELECT desk, COUNT(*), SUM(carded = 0) FROM questions GROUP BY desk`, after, nil)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var desk string
		var count questionCount
		if err := rows.Scan(&desk, &count.Total, &count.Uncarded); err != nil {
			return err
		}
		q.ByDesk[desk] = count
		q.Total += count.Total
		q.Uncarded += count.Uncarded
	}
	if err := rows.Err(); err != nil {
		return err
	}
	q.Carded = q.Total - q.Uncarded
	recent, err := tx.QueryContext(ctx, reportedQuestions+`SELECT desk, task, at, question FROM questions
		WHERE carded = 0 ORDER BY at DESC, reply_id DESC LIMIT 20`, after, nil)
	if err != nil {
		return err
	}
	defer func() { _ = recent.Close() }()
	for recent.Next() {
		var row questionRow
		if err := recent.Scan(&row.Desk, &row.Task, &row.At, &row.Question); err != nil {
			return err
		}
		q.Recent = append(q.Recent, row)
	}
	return recent.Err()
}

func (r *openCardReport) read(ctx context.Context, tx *sql.Tx, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(
			CASE WHEN json_valid(c.post) THEN NULLIF(json_extract(c.post, '$.desk'), '') END,
			NULLIF(a.asker, ''), ?), c.posted_at < ?2 AND NOT EXISTS (
				SELECT 1 FROM card_chat ch WHERE ch.card = c.ts AND ch.at >= ?2)
		FROM cards c LEFT JOIN aliases al ON al.alias = c.task
		LEFT JOIN task_askers a ON a.task_id = COALESCE(al.task_id, c.task)
		WHERE c.answered_at = '' AND c.posted_at != ''`, primaryAdminLogin, now.Add(-7*24*time.Hour).UTC().Format(timeFormat))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var desk string
		var idle bool
		if err := rows.Scan(&desk, &idle); err != nil {
			return err
		}
		r.ByDesk[desk]++
		if idle {
			r.Idle7d++
		}
	}
	return rows.Err()
}

func cardRuleWindow(hours string) (time.Duration, error) {
	if hours == "" {
		return 24 * time.Hour, nil
	}
	n, err := strconv.ParseInt(hours, 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/int64(time.Hour) {
		return 0, errors.New("hours must be a positive number of whole hours")
	}
	return time.Duration(n) * time.Hour, nil
}

func (s *server) liveCardRule(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "card rule is visible only to Admin")
		return
	}
	s.serveCardRule(w, r)
}

func (s *server) serveCardRule(w http.ResponseWriter, r *http.Request) {
	window, err := cardRuleWindow(r.URL.Query().Get("hours"))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	report, err := s.cardRuleReport(r.Context(), time.Now(), window)
	if err != nil {
		fail(w, 503, "card rule report unavailable")
		return
	}
	respond(w, 200, report)
}

func runCardRuleCommand(socket string, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("card-rule", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	hours := flags.Int64("hours", 24, "number of hours of chat questions to include")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: frontdesk-service card-rule [-hours 24]")
	}
	param := strconv.FormatInt(*hours, 10)
	if _, err := cardRuleWindow(param); err != nil {
		return err
	}
	return getAdmin(socket, "card-rule?hours="+param, out)
}

// slackMessageLink is a link to one Slack message.
// Its parts are short (a workspace name has at most 21 characters, a timestamp 16 digits) and it must end there, so no
// credential-length run fits in or runs on from it.
var slackMessageLink = regexp.MustCompile(`https://[a-z0-9-]{1,21}\.slack\.com/archives/[A-Z0-9]{1,12}/p[0-9]{16}(?:$|[^A-Za-z0-9_\-+/=])`)

// linkParts splits a link into its parts, so redact sees only what each part holds, not the link's own long run.
var linkParts = strings.NewReplacer("/", " ", ".", " ")

// redactWait redacts a wait's line except its Slack message links, which name a message, not a credential.
func redactWait(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range slackMessageLink.FindAllStringIndex(s, keptLinksMax) {
		link, around := s[m[0]:m[1]], s[:m[0]]+linkStandIn+s[m[1]:]
		if parts := linkParts.Replace(link); redact(parts) != parts || // a credential pattern inside it (an xoxb- workspace)
			strings.Count(redact(around), linkStandIn) != strings.Count(around, linkStandIn) { // or around it (Bearer <link>)
			continue // not kept: redacted with the text around it
		}
		b.WriteString(redact(s[last:m[0]]))
		b.WriteString(link)
		last = m[1]
	}
	b.WriteString(redact(s[last:]))
	return b.String()
}

// linkStandIn takes a link's place to see whether redact would take it as part of the text around it; when redact removes
// any stand-in (the text may hold its own), the link is not kept. keptLinksMax bounds that work on a long line.
const (
	linkStandIn  = "https://slacklink"
	keptLinksMax = 3
)
