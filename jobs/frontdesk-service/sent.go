package frontdesk

import (
	"context"
	"slices"
	"time"
)

// Messages sent: the stats panel shows how many messages its viewer sent the factory per hour and day, next
// to the tokens. A message counts once, when it is sent on the Front desk page: a main-chat or thread message is its row in
// messages (sender = the login), and a side-chat message, which has no such row, is a row of side_sent. Not counted: card
// answers (sent by factory-cards) and a side chat's handoff to its desk (it was counted when sent in the side chat).
const sideSentSchema = `
CREATE TABLE IF NOT EXISTS side_sent (
	id     TEXT PRIMARY KEY,
	sender TEXT NOT NULL,
	at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS side_sent_sender ON side_sent (sender, at);`

type sentQuarter struct {
	At time.Time `json:"at"` // the quarter hour, UTC: every time zone's days start on one, so the page can count a local day exactly
	N  int       `json:"n"`
}

func (s *store) addSideSent(ctx context.Context, id, sender string, at time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, "INSERT INTO side_sent (id, sender, at) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING",
		id, sender, at.UTC().Format(time.RFC3339Nano))
	return err
}

// sent is every quarter hour in which who sent messages, oldest first, with how many; the rest are left out.
func (s *store) sent(ctx context.Context, who string) ([]sentQuarter, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT json_extract(line, '$.at') FROM messages
			WHERE json_extract(line, '$.sender') = ? AND json_extract(line, '$.side') IS NULL
		UNION ALL SELECT at FROM side_sent WHERE sender = ?`, who, who)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	count := map[time.Time]int{}
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		t, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			continue
		}
		count[t.UTC().Truncate(15*time.Minute)]++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]sentQuarter, 0, len(count))
	for at, n := range count {
		out = append(out, sentQuarter{at, n})
	}
	slices.SortFunc(out, func(a, b sentQuarter) int { return a.At.Compare(b.At) })
	return out, nil
}
