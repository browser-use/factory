package frontdesk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// ledgerOf is every ledger line, for a test.
func ledgerOf(t *testing.T, st *store) []map[string]any {
	t.Helper()
	lines, err := st.ledgerRead(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// writeLedger adds lines to the ledger exactly as given, as a test's fixture.
func writeLedger(t *testing.T, st *store, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if _, err := st.writer.Exec("INSERT INTO ledger (line) VALUES (?)", l); err != nil {
			t.Fatal(err)
		}
	}
}

// Opening the store copies each record file in once, every line byte for byte and in order; later opens copy nothing more.
func TestImportRecords(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(home, ".local", "state", "front-desk"), 0o700); err != nil {
		t.Fatal(err)
	}
	ledger := `{"id":"a1","at":"2026-11-01T10:00:00+05:30","via":"front-desk","quote":"go <now>","sender":"admin","scope":{"kind":"feature","feature":"x"},"to":"Factory main"}
{"used": true, "at": "2026-11-02T10:00:00+05:30", "by": "x", "note": "odd but kept"}

{"used":"a1","at":"2026-11-02T10:00:00+05:30","by":"Factory main"}
`
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("factory-notes/approvals.jsonl", ledger)
	st, err := openHomeStore(DefaultPlugins(), ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.records(ctx, "ledger")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{}
	for _, l := range strings.Split(ledger, "\n") {
		if l != "" {
			want = append(want, l)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("ledger rows %d, want %d", len(got), len(want))
	}
	for i := range want {
		if string(got[i]) != want[i] {
			t.Errorf("row %d: %s, want %s", i, got[i], want[i])
		}
	}
	if _, err := st.ledgerAdd(ctx, "more", primaryAdminLogin, map[string]any{"kind": "feature"}, "x", "", ""); err != nil {
		t.Fatal(err)
	}
	_ = st.close()
	again, err := openHomeStore(DefaultPlugins(), ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(ledgerOf(t, again)); n != len(want)+1 {
		t.Fatalf("a second open changed the ledger to %d lines", n)
	}
	if _, err := again.ledgerUse(ctx, "a1", "me"); err == nil {
		t.Fatal("an approval the file had spent was spent again")
	}
}

// A file with a line that is not JSON stops the open, so nothing is half copied.
func TestImportRecordsRefusesBadLine(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".local", "state", "front-desk"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "factory-notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "factory-notes", "approvals.jsonl"), []byte(`{"id":"a"}`+"\n{torn\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openHomeStore(DefaultPlugins(), context.Background(), home); err == nil {
		t.Fatal("a torn file was copied")
	}
}

// Many spends of one approval at once: exactly one succeeds.
func TestLedgerUseOnceUnderRace(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	e, err := st.ledgerAdd(ctx, "go", primaryAdminLogin, map[string]any{"kind": "feature", "feature": "x"}, "x", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for range 8 {
		wg.Go(func() {
			if _, err := st.ledgerUse(ctx, e.ID, "me"); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d spends succeeded", ok)
	}
	if got, err := st.ledgerGet(ctx, e.ID); err != nil || got["quote"] != "go" {
		t.Fatalf("get %v %v", got, err)
	}
	if _, err := st.ledgerGet(ctx, "nope"); err == nil {
		t.Fatal("got an unknown approval")
	}
}

// Stores opened at once on the existing tasks.db, as the service and a command right after the deploy, copy the file once
// between them.
func TestImportRecordsOnceAcrossOpens(t *testing.T) {
	home := t.TempDir()
	_ = homeStore(t, home) // tasks.db is there before the deploy, and its new tables are empty
	if err := os.MkdirAll(filepath.Join(home, "factory-notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for i := range 400 {
		fmt.Fprintf(&lines, `{"id":"a%d","scope":{"kind":"feature","feature":"x"}}`+"\n", i)
	}
	if err := os.WriteFile(filepath.Join(home, "factory-notes", "approvals.jsonl"), []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			st, err := openHomeStore(DefaultPlugins(), context.Background(), home)
			if err == nil {
				_ = st.close()
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := len(ledgerOf(t, homeStore(t, home))); n != 400 {
		t.Fatalf("%d ledger lines, want 400", n)
	}
}

// Once copied, the old file is never read again: a torn or replaced file no longer matters.
func TestImportRecordsReadsNoFileOnceCopied(t *testing.T) {
	home := t.TempDir()
	ledger := filepath.Join(home, "factory-notes", "approvals.jsonl")
	if err := os.MkdirAll(filepath.Dir(ledger), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledger, []byte(`{"id":"a"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = homeStore(t, home)
	if err := os.WriteFile(ledger, []byte("{torn\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := len(ledgerOf(t, homeStore(t, home))); n != 1 {
		t.Fatalf("%d ledger lines", n)
	}
}

// The service and the commands open one existing store at once: each open sets up the schema without tripping on another.
func TestOpenStoreConcurrently(t *testing.T) {
	home := t.TempDir()
	_ = homeStore(t, home)
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 12 {
		wg.Go(func() {
			st, err := openHomeStore(DefaultPlugins(), context.Background(), home)
			if err == nil {
				_ = st.close()
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A torn line in a queue file is skipped, as its reader skipped it, so it cannot stop the service.
func TestImportQueueSkipsTornLine(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".local", "state", "approvals", "resume-pending.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"ts":"1.1","task":"t"}`+"\n{torn\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := recordsAs[pendingLine](context.Background(), homeStore(t, home), "resume_pending"); len(got) != 1 || got[0].TS != "1.1" {
		t.Fatalf("%+v", got)
	}
}

// The read-only open reads the ledger where nothing can be written: the state directory and the database are read-only, as
// in a side chat's mount, while the service keeps its WAL open.
func TestLedgerReadsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
	home := t.TempDir()
	st := homeStore(t, home)
	if _, err := st.ledgerAdd(context.Background(), "go", primaryAdminLogin, map[string]any{"kind": "feature", "feature": "x"}, "x", "", ""); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, ".local", "state", "front-desk")
	entries, _ := os.ReadDir(state)
	for _, e := range entries {
		if err := os.Chmod(filepath.Join(state, e.Name()), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(state, 0o700)
		for _, e := range entries {
			_ = os.Chmod(filepath.Join(state, e.Name()), 0o600)
		}
	})
	ro, err := openHomeStoreReadOnly(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ro.close() }()
	var out bytes.Buffer
	if err := runLedgerCommand(context.Background(), ro, []string{"match", "--scope", `{"feature":"x"}`}, &out); err != nil || !strings.Contains(out.String(), `"quote":"go"`) {
		t.Fatalf("match: %q %v", out.String(), err)
	}
	if _, err := ro.ledgerAdd(context.Background(), "no", primaryAdminLogin, map[string]any{"kind": "feature"}, "x", "", ""); err == nil {
		t.Fatal("a read-only open wrote")
	}
}

// A lookup past its deadline does not open the database, so it creates no WAL files in a home that a caller may be removing.
func TestReadOnlyOpenAfterDeadline(t *testing.T) {
	home := t.TempDir()
	homeStore(t, home)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if st, err := openHomeStoreReadOnly(ctx, home); !errors.Is(err, context.Canceled) {
		t.Fatalf("opened %v with a done context, error %v", st != nil, err)
	}
}

// A standing line is never spent: ledger use refuses it, and it still matches afterwards.
func TestLedgerUseRefusesStanding(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	scope := map[string]any{"kind": "feature", "feature": "who-decides-policy", "standing": true}
	e, err := st.ledgerAdd(ctx, "1: Yes, ship it", primaryAdminLogin, scope, "Skills", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ledgerUse(ctx, e.ID, "me"); err == nil || !strings.Contains(err.Error(), "is a standing line, which is never spent") {
		t.Fatalf("use of a standing line: error %v, want a refusal", err)
	}
	if got, err := st.ledgerMatch(ctx, scope); err != nil || len(got) != 1 {
		t.Fatalf("match after the refused use: %v %v", got, err)
	}
}

func TestLedgerSourceFingerprintsFailClosed(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	rendered := []byte("<pre>hello</pre>")
	source := writeLines(t, filepath.Join(home, "factory-notes", "plan.txt"), "hello")
	must(t, os.WriteFile(source, rendered, 0o600))
	fingerprint := fmt.Sprintf("sha256:%x", sha256.Sum256(rendered))
	st, err := openHomeStore(DefaultPlugins(), ctx, home)
	must(t, err)
	t.Cleanup(func() { _ = st.close() })
	writeLedger(t, st,
		fmt.Sprintf(`{"id":"old","scope":{"kind":"feature","feature":"export","source":%q,"fingerprint":%q}}`, source, fingerprint),
		`{"id":"stage","press":"old","scope":{"kind":"release_switch"}}`,
		`{"id":"stage-batch","press":"old","scope":{"kind":"release_switch"}}`,
		fmt.Sprintf(`{"id":"batch","scope":{"kind":"feature","source":%q,"fingerprint":%q}}`, source, fingerprint),
		`{"used":"stage-batch","by":"plugin-request:first"}`,
		`{"used":"batch","by":"plugin-request:first"}`)
	for _, scope := range []map[string]any{
		{"kind": "feature", "feature": "export"},
		{"source": source, "fingerprint": fingerprint},
		{"kind": "release_switch"},
	} {
		if got, err := st.ledgerMatch(ctx, scope); err != nil || len(got) != 0 {
			t.Errorf("ledger match %v = %v, %v; want no match", scope, got, err)
		}
	}
	host := pluginHost{store: st}
	matches, err := host.MatchApprovals(ctx, []factory.ApprovalQuery{{Feature: "export"}, {Feature: "export", ID: "old"}})
	must(t, err)
	if matches[0].Found || matches[1].Found {
		t.Errorf("plugin matched a source approval: %v", matches)
	}
	evidence, err := host.ListApprovalEvidence(ctx)
	must(t, err)
	if len(evidence) != 0 {
		t.Errorf("plugin listed source approval evidence: %v", evidence)
	}
	before := len(ledgerOf(t, st))
	for _, id := range []string{"batch", "stage-batch"} {
		if reused, err := st.ledgerUseForPlugin(ctx, id, "second"); reused || err == nil || !strings.Contains(err.Error(), "no longer matches") {
			t.Errorf("batch reused %s: %v, %v", id, reused, err)
		}
	}
	for _, id := range []string{"old", "stage"} {
		if _, err := st.ledgerUse(ctx, id, "worker"); err == nil || !strings.Contains(err.Error(), "no longer matches") {
			t.Errorf("ledger use %s: %v; want no longer matches", id, err)
		}
	}
	if got := len(ledgerOf(t, st)); got != before {
		t.Errorf("refused spends changed the ledger from %d to %d lines", before, got)
	}
}

func TestLedgerMatchBaseEligibility(t *testing.T) {
	st := testStore(t)
	writeLedger(t, st,
		`{"id":"used-standing","scope":{"kind":"release","standing":true}}`,
		`{"id":"used-legacy-standing","standing":true,"scope":{"kind":"release"}}`,
		`{"id":"unused-standing","scope":{"kind":"release","standing":true}}`,
		`{"id":"unused-legacy-standing","standing":true,"scope":{"kind":"release"}}`,
		`{"id":"direct-revoke","scope":{"kind":"release","standing":true}}`,
		`{"id":"press-revoke","press":"press","scope":{"kind":"release","standing":true}}`,
		`{"id":"expired","expires":"1999-12-31T23:59:59Z","scope":{"kind":"release","standing":true}}`,
		`{"id":123,"scope":{"kind":"release"}}`,
		`{"used":"used-standing"}`,
		`{"used":"used-legacy-standing"}`,
		`{"used":123}`,
		`{"revoked":"direct-revoke"}`,
		`{"revoked":"press"}`)
	got, err := st.ledgerMatch(t.Context(), map[string]any{"kind": "release"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []any
	for _, line := range got {
		ids = append(ids, line["id"])
	}
	if want := []any{"unused-standing", "unused-legacy-standing"}; !slices.Equal(ids, want) {
		t.Fatalf("ledgerMatch IDs = %v, want %v", ids, want)
	}
}

func TestLedgerMatchChecksExpiryPerCandidate(t *testing.T) {
	expiry := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	stamp := expiry.Format(time.RFC3339)
	lines := []map[string]any{
		{"id": "before-expiry", "expires": stamp},
		{"id": "at-expiry", "expires": stamp},
	}
	current := expiry.Add(-time.Nanosecond)
	got := (ledgerMatchState{}).matchLedgerLines(lines, nil, func() time.Time {
		instant := current
		current = expiry
		return instant
	})
	if len(got) != 1 || got[0]["id"] != "before-expiry" {
		t.Fatalf("matchLedgerLines = %v, want only the candidate checked before expiry", got)
	}
}

// A revoked approval no longer matches and cannot be spent; only an admin revokes, and only a known line.
func TestLedgerRevoke(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	scope := map[string]any{"kind": "release_switch_standing", "standing": true}
	e, err := st.ledgerAdd(ctx, "go", primaryAdminLogin, scope, "promoter", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ledgerRevoke(ctx, e.ID, "dana@staff.example.com", "stop"); err == nil {
		t.Fatal("a teammate revoked an admin line")
	}
	if err := st.ledgerRevoke(ctx, "nope", primaryAdminLogin, "stop"); err == nil {
		t.Fatal("revoked an unknown line")
	}
	if err := st.ledgerRevoke(ctx, e.ID, primaryAdminLogin, "stop"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ledgerMatch(ctx, scope); err != nil || len(got) != 0 {
		t.Fatalf("match after revoke: %v %v", got, err)
	}
	if _, err := st.ledgerUse(ctx, e.ID, "me"); err == nil {
		t.Fatal("spent a revoked line")
	}
	if _, err := st.ledgerGet(ctx, e.ID); err == nil {
		t.Fatal("got a revoked line, which jobs/monitor/aws-as would take as a rollback approval")
	}
}

func TestLedgerPluginSpendRejectsStaleSnapshot(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	const approval = "approval"
	writeLedger(t, st, `{"id":"approval","scope":{"kind":"feature"}}`)
	stale := ledgerOf(t, st)
	if reused, err := st.ledgerUseForPlugin(ctx, approval, "first"); err != nil || reused {
		t.Fatalf("first spend: reused=%v, err=%v", reused, err)
	}
	line, err := st.ledgerSpendFrom(ctx, stale, approval, pluginSpendPrefix+"second", true)
	if err == nil || !strings.Contains(err.Error(), "is already used or revoked") || line != nil {
		t.Fatalf("second spend from stale snapshot: line=%v, err=%v; want already used refusal", line, err)
	}
	if reused, err := st.ledgerUseForPlugin(ctx, approval, "second"); err != nil || !reused {
		t.Fatalf("second request with a fresh snapshot: reused=%v, err=%v; want permitted reuse", reused, err)
	}
	lines := ledgerOf(t, st)
	if len(lines) != 2 || lines[1]["used"] != approval || lines[1]["by"] != pluginSpendPrefix+"first" {
		t.Fatalf("ledger = %v; want approval and only the first spend", lines)
	}
}

func TestLedgerPluginReuseAfterConcurrentRevoke(t *testing.T) {
	for _, revoked := range []string{"approval", "press"} {
		t.Run(revoked, func(t *testing.T) {
			st := testStore(t)
			ctx := context.Background()
			for _, entry := range []ledgerEntry{{ID: "press"}, {ID: "approval", Press: "press"}} {
				if err := st.appendRecord(ctx, "ledger", entry); err != nil {
					t.Fatal(err)
				}
			}
			if reused, err := st.ledgerUseForPlugin(ctx, "approval", "first"); err != nil || reused {
				t.Fatalf("first use: reused=%v, err=%v", reused, err)
			}
			lines := ledgerOf(t, st)
			if err := st.ledgerRevoke(ctx, revoked, primaryAdminLogin, "stop"); err != nil {
				t.Fatal(err)
			}
			if line, err := st.ledgerSpendFrom(ctx, lines, "approval", pluginSpendPrefix+"second", true); err == nil || !strings.Contains(err.Error(), "is revoked") || line != nil {
				t.Fatalf("reuse after revoking %s: line=%v, err=%v", revoked, line, err)
			}
		})
	}
}
