package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/sqltx"
)

// usageKeepDays is how many days of llm_usage keep one row per call; older calls are folded into one row per day and
// every key `frontdesk-service tokens` groups by (model, service, task, session, source), plus the session id that renames
// follow, with the calls counted and the cost kept as it was, so every total stays the same. The table grew about 6 MB a day
// kept per call.
const usageKeepDays = 30

// usageFoldBefore is the start, in UTC, of the oldest day the next fold keeps per call.
func usageFoldBefore(now time.Time, dayLocation *time.Location) string {
	day := now.In(dayLocation).AddDate(0, 0, -(usageKeepDays - 1))
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, dayLocation).UTC().Format(TimeFormat)
}

// usageFolded is the end, in UTC, of the newest folded day, or "" before the first fold. A call older than it was folded or
// came over usageKeepDays late; its uid is gone, so storing it again would count it twice.
func usageFolded(ctx context.Context, tx *sql.Tx, dayLocation *time.Location) (string, error) {
	var last sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT max(at) FROM llm_usage WHERE uid >= 'day:' AND uid < 'day;'`).Scan(&last); err != nil || !last.Valid {
		return "", err
	}
	at, err := time.Parse(TimeFormat, last.String)
	if err != nil {
		return "", err
	}
	return at.In(dayLocation).AddDate(0, 0, 1).UTC().Format(TimeFormat), nil
}

// usageSum is the calls of one day and key, added up.
type usageSum struct {
	keys                    []string // day, model, service, task, session, source, session id
	calls                   int64
	input, read, write, out int64
	cost                    float64
	priced                  bool
}

// usageToFold adds up the per-call rows older than before by day and key.
func (cfg Config) usageToFold(ctx context.Context, tx *sql.Tx, before string) (map[string]*usageSum, error) {
	rows, err := tx.QueryContext(ctx, `SELECT date(at, ?), model, service, task, session, source, session_id, input, cache_read, cache_write, output
		FROM llm_usage WHERE at < ? AND NOT (uid >= 'day:' AND uid < 'day;')`, cfg.dayOffset(), before)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	sums := map[string]*usageSum{}
	for rows.Next() {
		var keys [7]string
		var input, read, write, out int64
		if err := rows.Scan(&keys[0], &keys[1], &keys[2], &keys[3], &keys[4], &keys[5], &keys[6], &input, &read, &write, &out); err != nil {
			return nil, err
		}
		id, err := json.Marshal(keys)
		if err != nil {
			return nil, err
		}
		x := sums[string(id)]
		if x == nil {
			x = &usageSum{keys: keys[:]}
			sums[string(id)] = x
		}
		x.calls++
		x.input, x.read, x.write, x.out = x.input+input, x.read+read, x.write+write, x.out+out
		cost, ok := usageCost(keys[1], input, read, write, out)
		x.cost, x.priced = x.cost+cost, ok
	}
	return sums, rows.Err()
}

// RollUp folds the per-call rows older than usageKeepDays into their day's rows, in one transaction. A call that arrives
// after its day was folded is added to that day's row. A folded row's cost is fixed at the prices of the day it was folded;
// a model with no price then keeps no cost and counts as unpriced.
func (s Ledger) RollUp(ctx context.Context, now time.Time) (int64, error) {
	dayLocation := s.Config.location()
	before := usageFoldBefore(now, dayLocation)
	var folded int64
	err := sqltx.Run(ctx, s.Writer, func(tx *sql.Tx) error {
		sums, err := s.Config.usageToFold(ctx, tx, before)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM llm_usage WHERE at < ? AND NOT (uid >= 'day:' AND uid < 'day;')`, before); err != nil {
			return err
		}
		for id, x := range sums {
			day, err := time.ParseInLocation(dayFormat, x.keys[0], dayLocation)
			if err != nil {
				return err
			}
			var cost any
			if x.priced {
				cost = x.cost
			}
			// a day's row folded before gains these calls; its cost stays empty only while neither side has one
			if _, err := tx.ExecContext(ctx, `INSERT INTO llm_usage (uid, at, model, service, task, session, source, session_id, input, cache_read, cache_write, output, calls, cost)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(uid) DO UPDATE SET input = input + excluded.input, cache_read = cache_read + excluded.cache_read,
					cache_write = cache_write + excluded.cache_write, output = output + excluded.output, calls = calls + excluded.calls,
					cost = CASE WHEN cost IS NULL AND excluded.cost IS NULL THEN NULL ELSE coalesce(cost, 0) + coalesce(excluded.cost, 0) END`,
				"day:"+id, day.UTC().Format(TimeFormat), x.keys[1], x.keys[2], x.keys[3], x.keys[4], x.keys[5], x.keys[6],
				x.input, x.read, x.write, x.out, x.calls, cost); err != nil {
				return err
			}
			folded += x.calls
		}
		return nil
	})
	return folded, err
}
