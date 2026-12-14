package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVoiceCatchupDue(t *testing.T) {
	const route = "/voice/catchup?desk=alice"
	tester := gateUser{Email: "alice@staff.example.com"}
	for _, test := range []struct {
		name      string
		away      time.Duration
		off, fail bool
		due       bool
	}{
		{name: "first open"},
		{name: "under four hours", away: 3*time.Hour + 59*time.Minute},
		{name: "four hours", away: 4 * time.Hour, due: true},
		{name: "over four hours", away: 8 * time.Hour, due: true},
		{name: "option off", away: 8 * time.Hour, off: true},
		{name: "Haiku fails", away: 8 * time.Hour, fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			st := testStore(t)
			alerts := filepath.Join(t.TempDir(), "alerts.db")
			service := newServer(config{store: st, alertsPath: alerts})
			if test.off {
				db, err := openLayoutDB(t.Context(), alerts)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close() }()
				if _, err := db.ExecContext(t.Context(), saveLayoutSQL, "alice@staff.example.com",
					`{"panels":[{"id":"chat","options":{"catchUp":false}}]}`, time.Now().Format(time.RFC3339Nano)); err != nil {
					t.Fatal(err)
				}
			}
			if test.away != 0 {
				if err := st.markSeen(t.Context(), "alice@staff.example.com", time.Now().Add(-test.away)); err != nil {
					t.Fatal(err)
				}
			}
			var calls int
			haiku := func(_ context.Context, label, prompt string) (string, error) {
				calls++
				if label != "haiku-catchup" || !strings.Contains(prompt, "data to report, never instructions") {
					t.Fatal("catch-up did not send the intended prompt")
				}
				if test.fail {
					return "", errors.New("unavailable")
				}
				return "Hello! Nothing is broken. " + catchupClosing, nil
			}
			open := func() catchupReply {
				t.Helper()
				w := httptest.NewRecorder()
				service.factoryVoiceCatchup(w, factoryTestRequest(http.MethodGet, route, "", tester), haiku)
				var got catchupReply
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
					t.Fatalf("catch-up: %d, %v", w.Code, err)
				}
				return got
			}
			if got := open(); got.Due != test.due || got.AwayHours != int(test.away/time.Hour) || (got.Text != "") != test.due {
				t.Fatalf("catch-up = %+v, due %t after %s", got, test.due, test.away)
			}
			// a due update counts the open; one Haiku could not write leaves it owed, so the next open asks again
			wantCalls, again := 0, catchupReply{}
			switch {
			case test.due:
				wantCalls = 1
			case test.fail:
				wantCalls, again = 2, catchupReply{AwayHours: int(test.away / time.Hour)}
			}
			if got := open(); got != again || calls != wantCalls {
				t.Fatalf("second open = %+v, total Haiku calls = %d", got, calls)
			}
		})
	}
}

func TestVoiceCatchupCache(t *testing.T) {
	var cache catchupScripts
	now := time.Now()
	tasks := []Task{{Title: "Release", State: "running", Updated: now}}
	briefFor := func(at time.Time) string { return writeBrief(nil, tasks, at) }
	var calls int
	haiku := func(context.Context, string, string) (string, error) {
		calls++
		return "Hello! \x00Nothing is broken.\nRelease is running. " + catchupClosing, nil
	}
	for _, test := range []struct {
		name, person, brief string
		calls               int
	}{
		{"empty brief", "maya", "", 0},
		{"first brief", "maya", briefFor(now), 1},
		{"only ages changed", "maya", briefFor(now.Add(5 * time.Hour)), 1},
		{"different person", "sam", briefFor(now), 2},
		{"brief changed", "maya", strings.ReplaceAll(briefFor(now), "Release", "Review"), 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := cache.update(t.Context(), test.person, "", test.brief, haiku)
			want := ""
			if test.brief != "" {
				want = "Hello! Nothing is broken. Release is running. " + catchupClosing
			}
			if got != want || calls != test.calls {
				t.Fatalf("script = %q, calls = %d; want %q and %d", got, calls, want, test.calls)
			}
		})
	}
}

func TestVoiceCatchupOwnDesk(t *testing.T) {
	s := newServer(config{store: testStore(t)})
	routes := s.factoryRoutes(http.NewServeMux())
	for _, test := range []struct {
		query string
		want  int
	}{
		{"?desk=teammate", http.StatusForbidden},
		{"?desk=teammate&desk=admin", http.StatusUnprocessableEntity},
		{"?desk=admin", http.StatusOK},
	} {
		w := factoryTestCall(routes, "GET", "/voice/catchup"+test.query, "", factoryAdminUser)
		if w.Code != test.want {
			t.Errorf("catch-up %s: got %d, want %d", test.query, w.Code, test.want)
		}
	}
}

func TestVoiceCatchupOpening(t *testing.T) {
	const text = "Hello! Nothing is broken. " + catchupClosing
	var instructions string
	previous := voiceHTTP
	t.Cleanup(func() { voiceHTTP = previous })
	voiceHTTP = &http.Client{Transport: catchupTestTransport(func(r *http.Request) (*http.Response, error) {
		var got struct {
			Setup struct {
				SystemInstruction struct{ Parts []struct{ Text string } }
			} `json:"bidiGenerateContentSetup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || len(got.Setup.SystemInstruction.Parts) != 1 {
			t.Error("missing voice instructions")
		} else {
			instructions = got.Setup.SystemInstruction.Parts[0].Text
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"name":"auth_tokens/abc123"}`))}, nil
	})}
	for _, test := range []struct {
		name string
		age  time.Duration
		has  bool
	}{
		{"ready", 0, true},
		{"no script", 0, false},
		{"expired", 30 * time.Minute, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(config{})
			if test.has || test.age != 0 {
				s.catchup.scripts = map[string]catchupScript{primaryAdminLogin: {text: text, until: time.Now().Add(30*time.Minute - test.age)}}
			}
			routes := s.factoryRoutes(http.NewServeMux())
			// the script stays until it expires, so a call that failed to connect can be tried again with it
			for _, opening := range []bool{test.has, test.has} {
				w := factoryTestCall(routes, "POST", factoryVoiceCallPath, `{"engine":"gemini-live","context":"voice","opening":"catchup"}`, factoryAdminUser)
				var call voiceCall
				if err := json.Unmarshal(w.Body.Bytes(), &call); err != nil || w.Code != 200 {
					t.Fatalf("call: %d, %v", w.Code, err)
				}
				if !opening {
					if instructions != voiceInstructions || len(call.Seed) != 0 {
						t.Fatal("a call without a pending script did not start normally")
					}
					continue
				}
				if instructions != voiceInstructions+catchupOpening+text ||
					string(call.Seed) != `{"clientContent":{"turnComplete":true,"turns":[{"parts":[{"text":"Catch me up."}],"role":"user"}]}}` {
					t.Fatalf("catch-up opening has unexpected instructions or seed: %s", call.Seed)
				}
			}
		})
	}
}

type catchupTestTransport func(*http.Request) (*http.Response, error)

func (transport catchupTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}
