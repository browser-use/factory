package frontdesk

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func switchServer(t *testing.T) (http.Handler, config, func() []map[string]any) {
	t.Helper()
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	cfg := config{key: "k", login: "admin", allowedIPs: allowed, switchPath: filepath.Join(dir, "factory-switch.json"),
		mainInbox: filepath.Join(dir, "inbox.jsonl"), store: testStore(t)}
	return newHandler(cfg), cfg, func() []map[string]any { return ledgerOf(t, cfg.store) }
}

func switchCall(h http.Handler, method, body string) *httptest.ResponseRecorder {
	return switchCallAt(h, "/switch", method, body)
}

func switchCallAt(h http.Handler, path, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer k")
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSwitchRefusesWhoseWordDoesNotCount(t *testing.T) {
	h, cfg, ledger := switchServer(t)
	for _, sender := range []string{"local-codex", "factory-test", "invalid+desk@example.net", "factory-check@staff.example.com", "Admin", "admin@staff.example.com", ""} {
		if w := switchCall(h, "POST", `{"sender":"`+sender+`","state":"off"}`); w.Code != 403 && w.Code != 400 {
			t.Fatalf("sender %q got %d", sender, w.Code)
		}
	}
	if _, err := os.Stat(cfg.switchPath); err == nil || len(ledger()) != 0 {
		t.Fatal("a refused sender changed something")
	}
}

func TestSwitchFlipRecordsAndTellsFactoryMain(t *testing.T) {
	h, cfg, ledger := switchServer(t)
	w := switchCall(h, "POST", `{"sender":"admin","state":"off"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"off"`) || !strings.Contains(w.Body.String(), `"by":"admin"`) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if w := switchCall(h, "GET", ""); !strings.Contains(w.Body.String(), `"state":"off"`) {
		t.Fatalf("read back %s", w.Body)
	}
	if l := ledger(); len(l) != 1 || l[0]["via"] != "front-desk" || l[0]["to"] != "Factory main" {
		t.Fatalf("ledger %v", l)
	}
	if raw, _ := os.ReadFile(cfg.mainInbox); !strings.Contains(string(raw), `"kind":"factory-switch"`) || !strings.Contains(string(raw), `"state":"off"`) {
		t.Fatalf("inbox %q", raw)
	}
	// the same state again changes nothing
	switchCall(h, "POST", `{"sender":"admin","state":"off"}`)
	if len(ledger()) != 1 {
		t.Fatal("a repeat added a second ledger line")
	}
}

func TestSwitchFailedRecordRollsBack(t *testing.T) {
	h, cfg, _ := switchServer(t)
	if _, err := cfg.store.writer.Exec("ALTER TABLE ledger RENAME TO ledger_gone"); err != nil { // no ledger line can be written
		t.Fatal(err)
	}
	if w := switchCall(h, "POST", `{"sender":"admin","state":"off"}`); w.Code != 502 {
		t.Fatalf("got %d", w.Code)
	}
	if _, err := os.Stat(cfg.switchPath); err == nil {
		t.Fatal("a failed flip stayed saved")
	}
	// the retry works once the ledger does
	if _, err := cfg.store.writer.Exec("ALTER TABLE ledger_gone RENAME TO ledger"); err != nil {
		t.Fatal(err)
	}
	if w := switchCall(h, "POST", `{"sender":"admin","state":"off"}`); w.Code != 200 {
		t.Fatalf("retry got %d", w.Code)
	}
}
