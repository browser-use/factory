package usage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

var fixtureCalendar = Config{Zone: factory.FixedZone{Name: "IST", OffsetSeconds: 19800}}

func TestTokensCommandPreservesWriteErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		problem := errors.New("cannot write")
		get := func(_ string, out io.Writer) error {
			_, err := io.WriteString(out, `[{"keys":{"service":"worker"},"calls":1,"output":5,"total":5}]`)
			return err
		}
		for _, mode := range []string{"table", "note", "JSON"} {
			var args []string
			if mode == "JSON" {
				args = []string{"-json"}
			}
			err := fixtureCalendar.Tokens(args, func(out factory.CommandOutput) (int, error) {
				if mode != "note" || bytes.HasPrefix(out.Stdout, []byte("Cost is an estimate")) {
					return 0, problem
				}
				return len(out.Stdout), nil
			}, time.Now(), get)
			if err != problem {
				t.Errorf("%s write error = %v, want identical %v", mode, err, problem)
			}
		}
	})
}

func TestTrackerLoadsPersistedFilePositions(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TABLE llm_usage_positions (source TEXT, position INTEGER, name TEXT);
		INSERT INTO llm_usage_positions VALUES ('/tmp/example/session.jsonl', 123, 'Example'), ('vm:example', 456, '');`); err != nil {
		t.Fatal(err)
	}
	u := NewTracker(TrackerPaths{}, Ledger{DB: db}, nil, nil)
	if err := u.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(u.pos) != 1 || u.pos["/tmp/example/session.jsonl"] != 123 || u.names["session"] != "Example" {
		t.Fatalf("loaded positions %v and names %v", u.pos, u.names)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexScriptFailsOnlyOnARealFailure(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "sessions")
	wanted := `{"timestamp":"t","ordinal":3,"type":"turn_context","payload":{}}` + "\n"
	writeFile(t, filepath.Join(dir, "a.jsonl"), wanted+`{"type":"session_meta"}`+"\n")
	writeFile(t, filepath.Join(dir, "b.jsonl"), `{"type":"session_meta"}`+"\n") // no such line: not a failure
	run := func() (string, error) {
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(codexScript(0, 0))
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := run(); err != nil || out != wanted {
		t.Fatalf("%q %v", out, err)
	}
	if err := os.Chmod(filepath.Join(dir, "b.jsonl"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err == nil {
		t.Fatal("an unreadable log passed as a full read")
	}
}

func TestUsageTime(t *testing.T) {
	now := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{"7d": "2026-10-31T00:00:00.000Z", "24h": "2026-11-06T00:00:00.000Z", "2026-11-01": "2026-10-31T18:30:00.000Z"} {
		if got, err := usageTime(in, now, fixtureCalendar.location()); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	if _, err := usageTime("soon", now, fixtureCalendar.location()); err == nil {
		t.Error("soon parsed")
	}
}

func TestUsageCostAtListPrices(t *testing.T) {
	const m = 1_000_000
	for _, c := range []struct {
		model                string
		in, read, write, out int64
		want                 float64
	}{
		{"claude-opus-5-5", m, m, m, m, 4 + 0.20 + 8 + 20},
		{"claude-sonnet-5-5", m, m, m, m, 2 + 0.10 + 4 + 10},
		{"claude-haiku-5-5", 0, 100_000, 0, m, 0.001 + 0.50},             // a prompt at the threshold pays the short price
		{"claude-haiku-5-5", 1, 100_000, 0, m, 0.0000005 + 0.005 + 2.50}, // and one token over pays the long price on everything
		{"gpt-6.1-terra", m, m, m, m, 2 + 0.10 + 2.50 + 7.50},
		{"gpt-6.1-terra", 1000, 271_000, 0, m, 0.001 + 0.01355 + 5},
		{"gpt-6.1-sol", 1000, 271_000, 0, m, 0.002 + 0.0271 + 10},
		{"gpt-6.2-sol", 1000, 272_000, 0, m, 0.004 + 0.0544 + 15},
	} {
		got, ok := usageCost(c.model, c.in, c.read, c.write, c.out)
		if diff := got - c.want; !ok || diff > 1e-9 || diff < -1e-9 {
			t.Errorf("%+v: got %v %v", c, got, ok)
		}
	}
	if _, ok := usageCost("gpt-99", 1, 1, 1, 1); ok {
		t.Error("a model with no price got one")
	}
}
