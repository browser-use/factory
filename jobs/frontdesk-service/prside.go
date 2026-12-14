package frontdesk

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

const prSideSchema = `
CREATE TABLE IF NOT EXISTS pr_side (
	repo      TEXT NOT NULL,
	number    INTEGER NOT NULL,
	title     TEXT NOT NULL,
	url       TEXT NOT NULL,
	merged_at TEXT NOT NULL,
	product   INTEGER NOT NULL,
	factory   INTEGER NOT NULL,
	PRIMARY KEY (repo, number)
);
CREATE INDEX IF NOT EXISTS pr_side_merged ON pr_side (merged_at);
-- a pull request that changes both sides is product (sidesOf); rows stored before that said both
UPDATE pr_side SET factory = 0 WHERE product = 1 AND factory = 1;
CREATE TABLE IF NOT EXISTS pr_side_read (
	repo    TEXT PRIMARY KEY,
	through TEXT NOT NULL -- every merge before this was read
);`

type PRSide struct {
	Repo     string `json:"repo"`
	PR       int    `json:"pr"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	MergedAt string `json:"merged_at"`
	Product  bool   `json:"product"`
	Factory  bool   `json:"factory"`
}

// savePRSides holds one window's merges and moves the repo's read position to its end.
func (s *store) savePRSides(ctx context.Context, repo string, through time.Time, prs []PRSide) error {
	return inTx(ctx, s.writer, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pr_side_read (repo, through) VALUES (?, ?)
			ON CONFLICT (repo) DO UPDATE SET through = excluded.through`, repo, through.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		for _, p := range prs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO pr_side (repo, number, title, url, merged_at, product, factory) VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (repo, number) DO UPDATE SET title = excluded.title, url = excluded.url, merged_at = excluded.merged_at,
				product = excluded.product, factory = excluded.factory`, p.Repo, p.PR, p.Title, p.URL, p.MergedAt, p.Product, p.Factory); err != nil {
				return err
			}
		}
		return nil
	})
}

// sideCursor records a new repo's starting cursor at once so a failed first read starts there again.
func (s *store) sideCursor(ctx context.Context, repo string, initial time.Time) (time.Time, error) {
	if _, err := s.writer.ExecContext(ctx, "INSERT INTO pr_side_read (repo, through) VALUES (?, ?) ON CONFLICT (repo) DO NOTHING",
		repo, initial.UTC().Format(time.RFC3339)); err != nil {
		return time.Time{}, err
	}
	var through string
	if err := s.db.QueryRowContext(ctx, "SELECT through FROM pr_side_read WHERE repo = ?", repo).Scan(&through); err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, through)
}

func (s *store) prSides(ctx context.Context, since time.Time) ([]PRSide, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo, number, title, url, merged_at, product, factory FROM pr_side WHERE merged_at >= ?
		ORDER BY merged_at, repo, number`, since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []PRSide{}
	for rows.Next() {
		var p PRSide
		if err := rows.Scan(&p.Repo, &p.PR, &p.Title, &p.URL, &p.MergedAt, &p.Product, &p.Factory); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// livePRSides is GET /live/pr-sides?since=2026-08-01: every merged pull request held since that day, oldest first.
func (s *server) livePRSides(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	since, err := time.Parse(time.DateOnly, r.URL.Query().Get("since"))
	if err != nil {
		fail(w, 400, "since must be a date like 2026-08-01")
		return
	}
	prs, err := s.cfg.store.prSides(context.WithoutCancel(r.Context()), since)
	if err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	respond(w, 200, map[string]any{"prs": prs})
}
