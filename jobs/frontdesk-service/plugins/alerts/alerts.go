package alerts

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/filelock"
	"github.com/browser-use/factory/jobs/frontdesk-service/internal/sqlite"
	"github.com/browser-use/factory/jobs/frontdesk-service/internal/sqltx"
)

// Alert is one row of the alerts table in tasks.db, which `frontdesk-service alert` writes. An alert is open until it is
// cleared or dismissed.
type Alert struct {
	ID          string     `json:"id"`
	Key         string     `json:"key"`
	Severity    string     `json:"severity"`
	Title       string     `json:"title"`
	Source      string     `json:"source"`
	URL         string     `json:"url"` // the first link, read by the dashboard until it shows links
	Cause       string     `json:"cause"`
	Links       []Link     `json:"links,omitempty"`
	Log         string     `json:"log,omitempty"` // the end of the job's log, for a job with no page to link
	RaisedAt    time.Time  `json:"raised_at"`
	ClearedAt   *time.Time `json:"cleared_at"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
	// Check is the command that verifies the alert is over (alertcheck.go); with none, a review worker decides.
	Check        string     `json:"check,omitempty"`
	Review       bool       `json:"review,omitempty"`        // raised for review: no machine check can answer it
	Passes       int        `json:"passes,omitempty"`        // the check's passes in a row
	Verify       string     `json:"verify,omitempty"`        // "can't verify: ..." or a review's reason for staying open
	ReviewedAt   *time.Time `json:"reviewed_at,omitempty"`   // the last review session started
	ClosedReason string     `json:"closed_reason,omitempty"` // why it closed
	ClosedBy     string     `json:"closed_by,omitempty"`     // the person who pressed Close, which verifies nothing
	CheckPassed  bool       `json:"check_passed,omitempty"`  // its check has passed since that Close, so a new raise counts
	RaisedAgain  *time.Time `json:"raised_again,omitempty"`  // with no check: the last raise refused after that Close
	// Group, Investigation and what follows are the investigation by cause (alertgroups.go); open alerts of a group share them.
	Group         string `json:"group,omitempty"`
	Brief         string `json:"brief,omitempty"`         // the source's own brief for its investigation, a file
	Task          string `json:"task,omitempty"`          // the task id its source chose for the investigation
	Issue         string `json:"issue,omitempty"`         // the Factory issue its source filed for it, linked to the investigation's task
	Investigation string `json:"investigation,omitempty"` // the task of the started investigation
	StartError    string `json:"start_error,omitempty"`   // why the last start failed; the next pass tries again
	Result        string `json:"result,omitempty"`        // the investigation's one line
	False         bool   `json:"false,omitempty"`         // its investigation found it a false alarm or our own activity (alertrepeat.go)
	Covered       bool   `json:"covered,omitempty"`       // an investigation of another cause folded it in
}

// Link identifies evidence for an alert, such as a run, logs, a query or a message.
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Alerts struct {
	AsOf   time.Time    `json:"as_of"`
	Alerts []Alert      `json:"alerts"`
	Groups []AlertGroup `json:"groups"`
}

// Schema keeps each alert whole, as JSON, in raise order; the other columns are read from that JSON, for queries.
const Schema = `
CREATE TABLE IF NOT EXISTS alerts (
	seq           INTEGER PRIMARY KEY,
	id            TEXT NOT NULL UNIQUE,
	alert         TEXT NOT NULL,
	"key"         TEXT GENERATED ALWAYS AS (alert ->> 'key'),
	source        TEXT GENERATED ALWAYS AS (alert ->> 'source'),
	severity      TEXT GENERATED ALWAYS AS (alert ->> 'severity'),
	title         TEXT GENERATED ALWAYS AS (alert ->> 'title'),
	url           TEXT GENERATED ALWAYS AS (alert ->> 'url'),
	raised_at     TEXT GENERATED ALWAYS AS (alert ->> 'raised_at'),
	cleared_at    TEXT GENERATED ALWAYS AS (alert ->> 'cleared_at'),
	alert_group   TEXT GENERATED ALWAYS AS (alert ->> 'group'),
	investigation TEXT GENERATED ALWAYS AS (alert ->> 'investigation')
);`

// OpenDB opens the alerts in the database at path, tasks.db. Every process on this VM that reads or writes alerts opens
// it itself. A write transaction takes the database's write lock as it begins, so no writer lands between another's read and write.
func OpenDB(ctx context.Context, path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sqlite.Open("file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, Schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// Latest returns every alert as it stands, oldest first.
func Latest(ctx context.Context, path string) ([]Alert, error) {
	db, err := OpenDB(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return ReadRows(ctx, db)
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func ReadRows(ctx context.Context, q queryer) ([]Alert, error) {
	rows, err := q.QueryContext(ctx, "SELECT alert FROM alerts ORDER BY seq")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Alert{}
	for rows.Next() {
		var raw []byte
		var a Alert
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// With runs change on every alert in one write transaction; save writes an alert whole, adding it if it is new.
func With(ctx context.Context, path string, change func(all []Alert, save func(Alert) error) error) error {
	db, err := OpenDB(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return sqltx.Run(ctx, db, func(tx *sql.Tx) error {
		all, err := ReadRows(ctx, tx)
		if err != nil {
			return err
		}
		return change(all, func(a Alert) error {
			return saveAlert(ctx, tx, a)
		})
	})
}

func saveAlert(ctx context.Context, tx *sql.Tx, a Alert) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO alerts(id, alert) VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET alert = excluded.alert", a.ID, string(raw))
	return err
}

// Import moves the alerts of alerts.jsonl into the table: the last line of
// each id was its state. Every process of this program runs it first, so none writes an alert before the history is in; it
// holds the file's old lock, which a program from before still writing it takes too, and leaves the lock file so they share
// one. It adds only ids the table lacks, then removes the file, so once that is gone it is one stat.
func Import(ctx context.Context, path, file string) (int, error) {
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	unlock, err := filelock.LockBlocking(file + ".lock")
	if err != nil {
		return 0, err
	}
	defer unlock()
	f, err := os.Open(file) //nolint:gosec // The old alerts file is in the operator home.
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	var order []string
	byID := map[string][]byte{} // each id's last line as written, with fields this program no longer reads
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		var a Alert
		if json.Unmarshal(line, &a) == nil && a.ID != "" && a.Title != "" && !a.RaisedAt.IsZero() {
			if _, seen := byID[a.ID]; !seen {
				order = append(order, a.ID)
			}
			byID[a.ID] = bytes.TrimSpace(line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	db, err := OpenDB(ctx, path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	var added int64
	err = sqltx.Run(ctx, db, func(tx *sql.Tx) error {
		for _, id := range order {
			res, err := tx.ExecContext(ctx, "INSERT INTO alerts(id, alert) VALUES (?, ?) ON CONFLICT(id) DO NOTHING", id, string(byID[id]))
			if err != nil {
				return fmt.Errorf("alert %s: %w", id, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			added += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(added), os.Remove(file)
}

func Open(all []Alert) []Alert {
	open := []Alert{}
	for _, a := range all {
		// dismissing is a note, except on old alerts dismissed before any had a check
		if a.ClearedAt == nil && (a.DismissedAt == nil || a.Check != "" || a.Review) {
			open = append(open, a)
		}
	}
	return open
}

var ErrNoAlert = errors.New("no such alert")

func Close(ctx context.Context, path, id, by string) (Alert, error) {
	var closed Alert
	err := With(ctx, path, func(all []Alert, save func(Alert) error) error {
		i := slices.IndexFunc(all, func(a Alert) bool { return a.ID == id })
		if i < 0 {
			return ErrNoAlert
		}
		closed = all[i]
		now := time.Now().In(ist)
		for _, a := range Open(all) {
			if GroupID(a) != GroupID(closed) {
				continue
			}
			a.ClearedAt, a.ClosedBy, a.ClosedReason = &now, by, "Closed by "+by+", not verified"
			if err := save(a); err != nil {
				return err
			}
		}
		return nil
	})
	return closed, err
}

// alertDetails is an alert's cause, links and log as plain text, for a worker.
func alertDetails(a Alert) string {
	out := "Raised " + a.RaisedAt.In(ist).Format("2 Jan 15:04 IST") + " by " + a.Source + ".\nCause: " + a.Cause
	for _, l := range a.Links {
		out += "\n" + l.Label + ": " + l.URL
	}
	if a.Log != "" {
		out += "\nLog (last lines):\n" + a.Log
	}
	return out
}

var ist = time.FixedZone("IST", 5*3600+1800)
