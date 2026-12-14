package frontdesk

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func TestRollUpUsageKeepsEveryTotal(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	start := time.Date(2026, 10, 1, 0, 0, 0, 0, ist)
	var rows []usage.Row
	for i := range 200 {
		at := start.Add(time.Duration(i) * 97 * time.Minute) // over about 13 days, across IST midnights
		model := []string{"claude-haiku-5-5", "gpt-6.1-terra", "new-model", "claude-opus-5-5"}[i%4]
		rows = append(rows, usage.Row{UID: fmt.Sprint("u", i), At: at.UTC().Format(usageTimeForm), Service: []string{"Monitor", "worker"}[i%2],
			Task: []string{"", "t1", "t2"}[i%3], Session: []string{"a", "b"}[i%2], SessionID: "id", Model: model,
			Input: int64(i), CacheRead: int64(i%5) * 60_000, CacheWrite: 7, Output: int64(i) * 3, Source: []string{"s1", "s2"}[i%2]})
	}
	if err := st.usageLedger().Save(ctx, rows, "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	totals := func() map[string]usage.Total {
		got, err := st.usageTotals(ctx, url.Values{"by": {"day,model,service,task,session,source"}})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]usage.Total{}
		for _, x := range got {
			m[fmt.Sprint(x.Keys)] = x
		}
		return m
	}
	count := func() (n int) {
		if err := st.db.QueryRow("SELECT COUNT(*) FROM llm_usage").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := totals()
	now := start.AddDate(0, 0, 37) // the first 8 days fold
	n, err := st.rollUpUsage(ctx, now)
	if err != nil || n == 0 || n == 200 {
		t.Fatalf("folded %d, %v", n, err)
	}
	var days int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM llm_usage WHERE uid LIKE 'day:%'").Scan(&days); err != nil {
		t.Fatal(err)
	}
	if days == 0 || days >= int(n) || count() != 200-int(n)+days {
		t.Fatalf("%d rows left after folding %d calls into %d", count(), n, days)
	}
	same := func(a, b map[string]usage.Total) {
		t.Helper()
		if len(a) != len(b) {
			t.Fatalf("%d lines, then %d", len(a), len(b))
		}
		for k, x := range a {
			y := b[k]
			if math.Abs(x.CostUSD-y.CostUSD) > 1e-9 {
				t.Errorf("%s: cost %v, then %v", k, x.CostUSD, y.CostUSD)
			}
			x.CostUSD, y.CostUSD = 0, 0
			if fmt.Sprint(x) != fmt.Sprint(y) {
				t.Errorf("%s: %+v, then %+v", k, x, y)
			}
		}
	}
	same(before, totals())
	if again, err := st.rollUpUsage(ctx, now); err != nil || again != 0 {
		t.Fatalf("a second fold folded %d, %v", again, err)
	}
	same(before, totals())

	// a call read again after its day was folded is not counted twice, whatever the clock says
	if err := st.usageLedger().Save(ctx, rows[:1], "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	same(before, totals())

	// a call first read after midnight moved the cutoff, but before that night's fold, is kept and folds the next night
	late := rows[len(rows)-1]
	late.UID, late.At = "late", start.AddDate(0, 0, 8).Add(time.Hour).UTC().Format(usageTimeForm)
	if late.At < start.AddDate(0, 0, 8).UTC().Format(usageTimeForm) || late.At >= start.AddDate(0, 0, 9).UTC().Format(usageTimeForm) {
		t.Fatalf("the late call's day %s is not the next to fold", late.At)
	}
	if err := st.usageLedger().Save(ctx, []usage.Row{late}, "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	want := totals()
	if fmt.Sprint(want) == fmt.Sprint(before) {
		t.Fatal("the late call was dropped")
	}
	if n, err := st.rollUpUsage(ctx, now.AddDate(0, 0, 1)); err != nil || n == 0 {
		t.Fatalf("folded %d, %v", n, err)
	}
	same(want, totals())

	// a rename still reaches the folded calls of its session
	renamed := usage.Row{Service: "Renamed", Task: "t9", Session: "Renamed", SessionID: "id"}
	if err := st.usageLedger().Save(ctx, nil, "", 0, "", &renamed); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM llm_usage WHERE session <> 'Renamed'").Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows kept the old name, %v", left, err)
	}
}
