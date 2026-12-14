package frontdesk

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

// Impact score: an agent gives each finished thread, task or piece of loop work
// 0.5 to 5 points for its impact, stored per desk; the stats panel shows its owner the score of the last 24 hours and per day.
// One entry per desk and task, so asking twice never scores twice; a second entry only doubles one, when the impact turned out
// clearly bigger than expected. Points are kept as halves, so sums are exact.
const pointsSchema = `
CREATE TABLE IF NOT EXISTS points (
	id      TEXT PRIMARY KEY,
	desk    TEXT NOT NULL,
	task    TEXT NOT NULL,
	halves  INTEGER NOT NULL,
	reason  TEXT NOT NULL,
	link    TEXT NOT NULL DEFAULT '',
	doubles TEXT,         -- the entry this one doubles
	at      TEXT NOT NULL -- pointsTime, UTC: when the work was done
);
CREATE UNIQUE INDEX IF NOT EXISTS points_task ON points (desk, task) WHERE doubles IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS points_doubled ON points (doubles) WHERE doubles IS NOT NULL;
CREATE INDEX IF NOT EXISTS points_desk ON points (desk, at);`

const pointsUsage = `usage: frontdesk-service points add --desk <desk> --task <id> --points <0.5..5> --reason "<one line>" [--link <url>] [--at <RFC 3339>]
       frontdesk-service points add --double <entry id> --reason "<why the impact is clearly bigger>" [--link <url>]
       frontdesk-service points list --desk <desk> [--days <n>]

Score each thread or task when you mark it done; a loop agent scores each piece of meaningful work (its own id as --task).
Each desk and task is scored once: adding it again changes nothing and prints the entry.

  Points  Example work
  0.5     short cold outreach
  1       an X post, a model launch, a reply to a good customer
  2       a small bug fix
  3       a heavy email, a legal redline, a big contract signed
  4       an important feature, a bigger bug
  5       a huge piece of work

--double adds an entry's points once more, only when the impact turned out clearly bigger than expected (a customer expands),
never for the outcome the work was meant to have. --at dates work done earlier (Cleanup, backfill); it defaults to now.`

type pointsEntry struct {
	ID      string
	Desk    string
	Task    string
	Halves  int
	Reason  string
	Link    string
	Doubles string
	At      time.Time
}

func (e pointsEntry) points() string { return strconv.FormatFloat(float64(e.Halves)/2, 'f', -1, 64) }

// pointsHalves reads 0.5 to 5 in steps of 0.5 as halves.
func pointsHalves(s string) (int, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || f < 0.5 || f > 5 || f*2 != math.Trunc(f*2) {
		return 0, false
	}
	return int(f * 2), true
}

func newPointsID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "pt_" + hex.EncodeToString(b)
}

// pointsTime is fixed width, so times compare as strings.
const pointsTime = "2006-01-02T15:04:05.000000000Z07:00"

const pointsColumns = "id, desk, task, halves, reason, link, COALESCE(doubles, ''), at"

func scanPoints(row interface{ Scan(...any) error }) (pointsEntry, error) {
	var e pointsEntry
	var at string
	if err := row.Scan(&e.ID, &e.Desk, &e.Task, &e.Halves, &e.Reason, &e.Link, &e.Doubles, &at); err != nil {
		return e, err
	}
	e.At, _ = time.Parse(time.RFC3339Nano, at)
	return e, nil
}

// addPoints stores e unless its desk and task (or, for a doubling, the entry it doubles) already have one; it returns the
// stored entry and whether it is new.
func (s *store) addPoints(ctx context.Context, e pointsEntry) (pointsEntry, bool, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	var doubles any
	if e.Doubles != "" {
		doubles = e.Doubles
	}
	res, err := s.writer.ExecContext(ctx, `INSERT INTO points (id, desk, task, halves, reason, link, doubles, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, e.ID, e.Desk, e.Task, e.Halves, e.Reason, e.Link, doubles, e.At.UTC().Format(pointsTime))
	if err != nil {
		return e, false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return e, n == 1, err
	}
	q, arg := "desk = ? AND task = ? AND doubles IS NULL", []any{e.Desk, e.Task}
	if e.Doubles != "" {
		q, arg = "doubles = ?", []any{e.Doubles}
	}
	got, err := scanPoints(s.db.QueryRowContext(ctx, "SELECT "+pointsColumns+" FROM points WHERE "+q, arg...))
	return got, false, err
}

func (s *store) pointsEntry(ctx context.Context, id string) (pointsEntry, error) {
	return scanPoints(s.db.QueryRowContext(ctx, "SELECT "+pointsColumns+" FROM points WHERE id = ?", id))
}

func (s *store) pointsList(ctx context.Context, desk string, since time.Time) ([]pointsEntry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+pointsColumns+" FROM points WHERE desk = ? AND at >= ? ORDER BY at, id",
		desk, since.UTC().Format(pointsTime))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []pointsEntry
	for rows.Next() {
		e, err := scanPoints(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// The page reads the quarters of the last pointsWindow (the 24 hours and the days its chart shows, in any time zone) and
// the best day ever, which reads every entry: it is worked out again only once the entries change.
const pointsWindow = 15 * 24 * time.Hour

type pointsQuarter struct {
	At time.Time `json:"at"` // the quarter hour, UTC, as in sent
	N  float64   `json:"n"`
}

type pointsBest struct {
	Day string  `json:"day"` // YYYY-MM-DD in the viewer's time zone
	N   float64 `json:"n"`
}

// scores is every quarter hour since since in which the given desks scored, oldest first, with the points; the rest are
// left out.
func (s *store) scores(ctx context.Context, desks []string, since time.Time) ([]pointsQuarter, error) {
	out := []pointsQuarter{}
	if len(desks) == 0 {
		return out, nil
	}
	list, err := json.Marshal(desks)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT at, halves FROM points WHERE desk IN (SELECT value FROM json_each(?)) AND at >= ?",
		string(list), since.UTC().Format(pointsTime))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	halves := map[time.Time]int{}
	for rows.Next() {
		var at string
		var n int
		if err := rows.Scan(&at, &n); err != nil {
			return nil, err
		}
		t, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			continue
		}
		halves[t.UTC().Truncate(15*time.Minute)] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for at, n := range halves {
		out = append(out, pointsQuarter{at, float64(n) / 2})
	}
	slices.SortFunc(out, func(a, b pointsQuarter) int { return a.At.Compare(b.At) })
	return out, nil
}

// bestDay is the day with the most points of the given desks, days starting at midnight offset minutes east of UTC; the
// earliest of equal days. nil before the first entry.
func (s *store) bestDay(ctx context.Context, desks []string, offset int) (*pointsBest, error) {
	if len(desks) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(desks)
	if err != nil {
		return nil, err
	}
	var b pointsBest
	var halves int
	err = s.db.QueryRowContext(ctx, `SELECT date(substr(at, 1, 19), ?) AS day, SUM(halves) AS n FROM points
		WHERE desk IN (SELECT value FROM json_each(?)) GROUP BY day ORDER BY n DESC, day LIMIT 1`,
		fmt.Sprintf("%+d minutes", offset), string(list)).Scan(&b.Day, &halves)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	b.N = float64(halves) / 2
	return &b, err
}

// bestMemo keeps each viewer's best day until an entry is added (the newest rowid changes); entries are never removed.
type bestMemo struct {
	mu sync.Mutex
	m  map[string]bestKept
}

type bestKept struct {
	gen  int64
	best *pointsBest
}

func (m *bestMemo) get(ctx context.Context, st *store, desks []string, offset int) (*pointsBest, error) {
	var gen int64
	if err := st.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(rowid), 0) FROM points").Scan(&gen); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s|%d", strings.Join(desks, ","), offset)
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.m[key]; ok && k.gen == gen {
		return k.best, nil
	}
	best, err := st.bestDay(ctx, desks, offset)
	if err != nil {
		return nil, err
	}
	if m.m == nil {
		m.m = map[string]bestKept{}
	}
	m.m[key] = bestKept{gen, best}
	return best, nil
}

// zoneOffset is the viewer's time zone as minutes east of UTC (tzo, which the page sends); UTC when missing or out of range.
func zoneOffset(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("tzo"))
	if err != nil || n < -12*60 || n > 14*60 {
		return 0
	}
	return n
}

// ownDesks is the desks whose score the viewer sees: their own desk and every further desk of theirs, removed ones too (their
// points stay the owner's); none unless the desk named by their login is registered to their email (Admin's always is).
func (d *desks) ownDesks(who string) []string {
	own, ok := deskIDOf(who)
	if !ok || !d.ownedBy(who, own) || (own != primaryAdminLogin && !strings.EqualFold(d.emailOf(own), who)) {
		return nil
	}
	d.mu.Lock()
	var further []string
	for _, r := range d.records {
		if r.Owner == own && r.ID != own {
			further = append(further, r.ID)
		}
	}
	d.mu.Unlock()
	out := []string{own}
	for _, id := range further {
		if d.ownedBy(who, id) {
			out = append(out, id)
		}
	}
	return out
}

// pointsDesks reads the desk registry the command checks --desk against: Admin's desk, and every desk that isn't removed.
func pointsDesks(path string) (func(string) bool, error) {
	var recs []deskRecord
	raw, err := os.ReadFile(path) //nolint:gosec // The registry path is fixed under the user's state directory.
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(raw, &recs); err != nil {
			return nil, err
		}
	}
	return func(id string) bool {
		return id == primaryAdminLogin || slices.ContainsFunc(recs, func(r deskRecord) bool { return r.ID == id && !r.Removed })
	}, nil
}

// runPointsCommand adds an entry, doubles one, or lists a desk's.
func runPointsCommand(ctx context.Context, st *store, known func(string) bool, args []string, out io.Writer, now time.Time) error {
	if len(args) == 0 || (args[0] != "add" && args[0] != "list") {
		return errors.New(pointsUsage)
	}
	fs := flag.NewFlagSet("points "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	desk, task, pts, reason := fs.String("desk", "", ""), fs.String("task", "", ""), fs.String("points", "", ""), fs.String("reason", "", "")
	link, double, at, days := fs.String("link", "", ""), fs.String("double", "", ""), fs.String("at", "", ""), fs.Int("days", 7, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return errors.New(pointsUsage)
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if args[0] == "list" {
		if !known(*desk) || *days < 1 || len(given) > 2 || (len(given) == 2 && !given["days"]) {
			return errors.New(pointsUsage)
		}
		list, err := st.pointsList(ctx, *desk, now.AddDate(0, 0, -*days))
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, e := range list {
			task := e.Task
			if e.Doubles != "" {
				task += " (doubles " + e.Doubles + ")"
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.ID, e.At.In(ist).Format("2 Jan 15:04"), e.points(), task, e.Reason)
		}
		return w.Flush()
	}
	if strings.ContainsAny(*reason, "\r\n") {
		return fmt.Errorf("--reason must be one line\n%s", pointsUsage)
	}
	e := pointsEntry{ID: newPointsID(), Reason: strings.TrimSpace(*reason), Link: strings.TrimSpace(*link), At: now}
	if e.Reason == "" || len(e.Reason) > 300 || strings.ContainsAny(e.Link, " \t\r\n") || len(e.Link) > 500 {
		return fmt.Errorf("--reason must be one line of at most 300 characters, --link one URL\n%s", pointsUsage)
	}
	if *double != "" {
		if given["desk"] || given["task"] || given["points"] || given["at"] {
			return fmt.Errorf("--double takes only --reason and --link: it doubles the entry as it is\n%s", pointsUsage)
		}
		orig, err := st.pointsEntry(ctx, *double)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("no points entry %s (frontdesk-service points list --desk <desk>)", *double)
		}
		if err != nil {
			return err
		}
		if orig.Doubles != "" {
			return fmt.Errorf("%s is itself a doubling; double the entry it doubles, %s, at most once", orig.ID, orig.Doubles)
		}
		e.Desk, e.Task, e.Halves, e.Doubles = orig.Desk, orig.Task, orig.Halves, orig.ID
	} else {
		halves, ok := pointsHalves(*pts)
		if !ok {
			return fmt.Errorf("--points must be 0.5 to 5 in steps of 0.5, not %q\n%s", *pts, pointsUsage)
		}
		if !known(*desk) {
			return fmt.Errorf("no desk %q\n%s", *desk, pointsUsage)
		}
		if !newTaskID.MatchString(*task) {
			return fmt.Errorf("--task must be a task, thread or work id (a-z, 0-9, . _ -), not %q", *task)
		}
		e.Desk, e.Task, e.Halves = *desk, *task, halves
		if *at != "" {
			t, err := time.Parse(time.RFC3339, *at)
			if err != nil || t.After(now) {
				return fmt.Errorf("--at must be an RFC 3339 time no later than now, not %q", *at)
			}
			e.At = t
		}
	}
	got, added, err := st.addPoints(ctx, e)
	if err != nil {
		return err
	}
	switch {
	case added && got.Doubles != "":
		_, _ = fmt.Fprintf(out, "doubled %s: %s more points for %s/%s (%s)\n", got.Doubles, got.points(), got.Desk, got.Task, got.ID)
	case added:
		_, _ = fmt.Fprintf(out, "added %s: %s points for %s/%s\n", got.ID, got.points(), got.Desk, got.Task)
	case got.Doubles != "":
		_, _ = fmt.Fprintf(out, "already doubled: %s (%s points, %s); nothing added\n", got.ID, got.points(), got.Reason)
	default:
		_, _ = fmt.Fprintf(out, "already scored: %s (%s points, %s); nothing added. Only a clearly bigger impact than expected: --double %s\n",
			got.ID, got.points(), got.Reason, got.ID)
	}
	return nil
}

func pointsRegistry(home string) string {
	return filepath.Join(home, ".local", "state", "front-desk", "desks.json")
}
