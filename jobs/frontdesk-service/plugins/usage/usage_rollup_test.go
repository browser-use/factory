package usage

import (
	"context"
	"database/sql"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	_ "modernc.org/sqlite"
)

func TestConfiguredCalendarAtMidnight(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = CreateTables(ctx, conn)
	_ = conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := MigrateTables(ctx, db); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Zone: factory.FixedZone{Name: "Fixture time", OffsetSeconds: -5400}}
	ledger := Ledger{DB: db, Writer: db, Config: cfg}
	day := time.Date(2026, 11, 1, 1, 30, 0, 0, time.UTC)
	rows := []Row{
		{UID: "before", At: day.Add(-time.Millisecond).Format(TimeFormat), Model: "unknown", Input: 5},
		{UID: "after", At: day.Format(TimeFormat), Model: "claude-opus-5-5", Input: 1_000_000},
	}
	if err := ledger.Save(ctx, rows, "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	query := url.Values{"by": {"day,model"}}
	before, err := ledger.Totals(ctx, query)
	if err != nil || len(before) != 2 || before[0].Keys["day"] != "2026-11-01" || before[1].Keys["day"] != "2026-10-31" {
		t.Fatalf("day groups: %+v, %v", before, err)
	}
	if report := cfg.SpendOf(before, 7, day.Add(-time.Millisecond)); report.Today != 0 || report.AllTime != 4 {
		t.Fatalf("spend on the previous day: %+v", report)
	}
	if report := cfg.SpendOf(before, 7, day); report.Today != 4 || report.AllTime != 4 {
		t.Fatalf("spend after midnight: %+v", report)
	}
	if count, err := ledger.RollUp(ctx, day.AddDate(0, 0, 40)); count != 2 || err != nil {
		t.Fatalf("folded %d calls, %v", count, err)
	}
	rows[0].UID = "late"
	if err := ledger.Save(ctx, rows[:1], "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	if after, err := ledger.Totals(ctx, query); !reflect.DeepEqual(after, before) || err != nil {
		t.Fatalf("totals after fold and replay: %+v, %v; before: %+v", after, err, before)
	}
}

func TestFoldedUnpricedRowsStayUnpricedAfterPriceChanges(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE llm_usage (uid TEXT PRIMARY KEY, at TEXT, model TEXT,
		service TEXT, task TEXT, session TEXT, source TEXT, session_id TEXT, input INTEGER, cache_read INTEGER,
		cache_write INTEGER, output INTEGER, calls INTEGER NOT NULL DEFAULT 1, cost REAL)`); err != nil {
		t.Fatal(err)
	}
	ledger := Ledger{DB: db, Writer: db, Config: fixtureCalendar}
	dayLocation := fixtureCalendar.location()
	start := time.Date(2026, 10, 1, 0, 0, 0, 0, dayLocation)
	now := start.AddDate(0, 0, 37)
	if at := usageFoldBefore(now, dayLocation); at != "2026-10-08T18:30:00.000Z" {
		t.Fatalf("cutoff: %s", at)
	}
	rows := []Row{
		{UID: "first", At: start.Add(time.Hour).UTC().Format(TimeFormat), Model: "new-model", Input: 100, CacheRead: 200},
		{UID: "second", At: start.Add(2 * time.Hour).UTC().Format(TimeFormat), Model: "new-model", CacheWrite: 300, Output: 400},
	}
	if err := ledger.Save(ctx, rows, "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	if folded, err := ledger.RollUp(ctx, now); err != nil || folded != 2 {
		t.Fatalf("folded %d calls, want 2: %v", folded, err)
	}
	var cost sql.NullFloat64
	if err := db.QueryRowContext(ctx, `SELECT cost FROM llm_usage WHERE uid LIKE 'day:%' AND model = 'new-model' AND calls = 2`).Scan(&cost); err != nil {
		t.Fatal(err)
	}
	if cost.Valid {
		t.Errorf("folded unpriced row has cost %v, want NULL", cost.Float64)
	}

	usagePrices["new-model"] = usagePrice{Input: 1, CacheRead: 1, CacheWrite: 1, Output: 1}
	defer delete(usagePrices, "new-model")
	totals, err := ledger.Totals(ctx, url.Values{"by": {"day,model"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(totals) != 1 {
		t.Fatalf("got %d totals, want one folded total: %+v", len(totals), totals)
	}
	total := totals[0]
	if total.Keys["day"] != "2026-10-01" || total.Keys["model"] != "new-model" || total.Calls != 2 ||
		total.Total != 1000 || total.UnpricedTokens != total.Total || total.CostUSD != 0 {
		t.Errorf("unexpected folded total after adding a price: %+v", total)
	}
}
