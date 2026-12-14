package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVoiceSettingsVoiceNeedsNoLayout(t *testing.T) {
	server := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	h := server.factoryRoutes(server.routes())
	bob, admin := gateUser{Email: secondaryAdminFixture}, factoryAdminUser
	assert := func(user gateUser, method, path, body string, want string) {
		t.Helper()
		response := factoryTestCall(h, method, path, body, user)
		if response.Code != 200 || strings.TrimSpace(response.Body.String()) != want {
			t.Fatalf("%s %s %s: %d %s; want 200 %s", user.Email, method, path, response.Code, response.Body, want)
		}
	}
	assert(bob, "GET", "/voice/settings", "", `{"engine":"gpt-live","chat_context":false,"voice":"marin"}`)
	assert(bob, "POST", "/voice/settings", `{"voice":"cedar"}`, `{"engine":"gpt-live","chat_context":false,"voice":"cedar"}`)
	assert(bob, "GET", "/voice/settings", "", `{"engine":"gpt-live","chat_context":false,"voice":"cedar"}`)
	// the voice never writes a layout over the page's default for that person
	assert(bob, "GET", "/layout", "", emptyFactoryLayout)
	assert(admin, "GET", "/voice/settings", "", `{"engine":"gpt-live","chat_context":true,"voice":"marin"}`)
}

func TestFactoryVoiceCallUsesSavedVoice(t *testing.T) {
	t.Setenv("FRONTDESK_GATE_ENV", "production")
	voices := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Session struct {
				Audio struct {
					Output struct {
						Voice string `json:"voice"`
					} `json:"output"`
				} `json:"audio"`
			} `json:"session"`
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		voices <- got.Session.Audio.Output.Voice
		_, _ = io.WriteString(w, `{"transport":{"sdp":"v=0 answer"}}`)
	}))
	t.Cleanup(upstream.Close)
	openAI := openAIVoice
	openAIVoice = upstream.URL
	t.Cleanup(func() { openAIVoice = openAI })
	path := filepath.Join(t.TempDir(), "tasks.db")
	h := newServer(config{alertsPath: path}).factoryRoutes(http.NewServeMux())
	staff := gateUser{Email: "lena.w@staff.example.com"}
	db, err := openLayoutDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveVoice(context.Background(), db, staff.Email, "cedar"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	body, _ := json.Marshal(map[string]string{"engine": "gpt-live", "sdp": voiceOffer})
	for _, test := range []struct {
		user gateUser
		want string
	}{{staff, "cedar"}, {factoryAdminUser, "marin"}} {
		if w := factoryTestCall(h, "POST", factoryVoiceCallPath, string(body), test.user); w.Code != 200 {
			t.Fatalf("%s: got %d %s", test.user.Email, w.Code, w.Body)
		}
		if got := <-voices; got != test.want {
			t.Fatalf("%s: session voice %q; want %q", test.user.Email, got, test.want)
		}
	}
}

func TestRunVoiceSet(t *testing.T) {
	dir := t.TempDir()
	registry, path := filepath.Join(dir, "desks.json"), filepath.Join(dir, "tasks.db")
	records := `[{"id":"bob","name":"Bob","email":"Bob@staff.example.com"},
		{"id":"bob-rudolf","owner":"bob","name":"Rudolf","email":"bob@staff.example.com"},
		{"id":"gone","name":"Gone","email":"gone@staff.example.com","removed":true}]`
	if err := os.WriteFile(registry, []byte(records), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runVoiceSet(context.Background(), registry, path, args, &out)
		return out.String(), err
	}
	voiceOf := func(email string) string {
		t.Helper()
		db, err := openLayoutDB(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		voice, err := loadVoice(context.Background(), db, email)
		if err != nil {
			t.Fatal(err)
		}
		return voice
	}
	if out, err := run("-desk", "bob", "Cedar"); err != nil || out != "bob's voice is cedar from their next call\n" {
		t.Fatalf("got %q, %v", out, err)
	}
	if got := voiceOf(secondaryAdminFixture); got != "cedar" {
		t.Fatalf("bob's voice %q; want cedar", got)
	}
	// a loop desk sets its owner's one voice
	if _, err := run("-desk", "bob-rudolf", "shimmer"); err != nil || voiceOf(secondaryAdminFixture) != "shimmer" {
		t.Fatalf("loop desk: %v, voice %q", err, voiceOf(secondaryAdminFixture))
	}
	if _, err := run("-desk", "admin", "ash"); err != nil || voiceOf("admin@staff.example.com") != "ash" {
		t.Fatalf("admin: %v", err)
	}
	for _, bad := range [][]string{
		{"-desk", "bob", "nova"}, {"-desk", "gone", "cedar"}, {"-desk", "nobody", "cedar"},
		{"bob", "cedar"}, {"-desk", "bob"}, {"-desk", "bob", "cedar", "extra"},
	} {
		if _, err := run(bad...); err == nil {
			t.Fatalf("%v: no error", bad)
		}
	}
	if got := voiceOf(secondaryAdminFixture); got != "shimmer" {
		t.Fatalf("a refused change moved the voice to %q", got)
	}
}

func TestCallVoiceFallsBackWhenStoreIsLocked(t *testing.T) {
	// a store whose voice table isn't made yet, while another connection holds the write lock: making the table waits
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE other (x)`); err != nil {
		t.Fatal(err)
	}
	s := newServer(config{alertsPath: path})
	start := time.Now()
	got := s.callVoice(factoryTestRequest("POST", factoryVoiceCallPath, "", gateUser{Email: "alice@staff.example.com"}))
	if took := time.Since(start); got != defaultVoice || took > 2*voiceReadWait {
		t.Fatalf("got %q after %s; want the default voice within %s", got, took, 2*voiceReadWait)
	}
}
