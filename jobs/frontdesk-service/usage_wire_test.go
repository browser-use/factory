package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

type usageFixtureResult struct {
	Name        string
	Status      int
	ContentType string `json:",omitempty"`
	Cache       string `json:",omitempty"`
	Stdout      string `json:",omitempty"`
	Stderr      string `json:",omitempty"`
}

type usageFixtureTransport func(*http.Request) (*http.Response, error)

func (transport usageFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func usageFixtureCommand(get func(string, io.Writer) error, now time.Time) func([]string, func(factory.CommandOutput) (int, error)) int {
	return (pluginRegistry{usageCommand(get, func() time.Time { return now })}).commands()["tokens"]
}

func usageWireFixtures(t *testing.T) []byte {
	t.Helper()
	var results []usageFixtureResult
	flags := log.Flags()
	log.SetFlags(0)
	t.Cleanup(func() { log.SetFlags(flags) })
	transport := http.DefaultTransport
	http.DefaultTransport = usageFixtureTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("default transport disabled for the fixture")
	})
	t.Cleanup(func() { http.DefaultTransport = transport })
	synctest.Test(t, func(t *testing.T) {
		st, now := spendStore(t), time.Now()
		if _, err := st.writer.Exec(`
			INSERT INTO tasks (id, title, updated) VALUES ('alpha', 'A', '2000-01-01T00:00:00Z'), ('beta', 'B', '2000-01-01T00:00:00Z');
			INSERT INTO task_area (task_id, area, source) VALUES ('alpha', 'Factory', 'hand'), ('beta', 'Cloud backend', 'hand');
			INSERT INTO prs (task_id, repo, number) VALUES ('alpha', 'your-org/infra', 1)`); err != nil {
			t.Fatal(err)
		}
		spendRow(t, st, "1999-11-29T18:29:59.999Z", "worker", "alpha", "claude-opus-5-5", 500_000)
		spendRow(t, st, "1999-11-29T18:30:00.000Z", "worker", "beta", "unknown", 11)
		spendRow(t, st, "1999-12-31T18:29:59.999Z", "worker", "beta", "unknown", 9)
		spendRow(t, st, "1999-12-31T18:30:00.000Z", "worker", "beta", "claude-opus-5-5", 1_000_000)
		spendRow(t, st, "1999-12-31T23:00:00.000Z", "monitor", "", "claude-sonnet-5-5", 500_000)
		admin := adminHandler("fixture-key", st, nil, nil, nil, nil)
		request := func(name string, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
			results = append(results, usageFixtureResult{Name: name, Status: rec.Code, ContentType: rec.Result().Header.Get("Content-Type"),
				Cache: rec.Header().Get("Cache-Control"), Stdout: rec.Body.String()})
			return rec
		}
		request("tokens route", admin, "GET", "/tokens?by=day,model", "")
		request("tokens invalid group", admin, "GET", "/tokens?by=task,nope", "")
		request("tokens missing group", admin, "GET", "/tokens", "")
		request("tokens wrong method", admin, "POST", "/tokens", "")
		get := func(path string, out io.Writer) error {
			rec := httptest.NewRecorder()
			admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+path, nil))
			if rec.Code != http.StatusOK {
				return fmt.Errorf("%d %s: %s", rec.Code, http.StatusText(rec.Code), strings.TrimSpace(rec.Body.String()))
			}
			_, err := out.Write(rec.Body.Bytes())
			return err
		}
		for _, args := range [][]string{
			nil, {"-json"}, {"-top", "1"}, {"-top=0"}, {"-top=-1"}, {"-json", "-top=1"}, {"-top=99"},
			{"-by=day,model,task,session,service,source", "-since=", "-json"}, {"-by=day,day", "-json"},
			{"-since=2000-01-01", "-until=2000-01-02", "-json"}, {"-since=24h", "-until=1h", "-json"},
			{"-service=worker", "-model=unknown", "-task=beta", "-session=s", "-source=test", "-json"},
			{"-source=absent", "-json"}, {"-source=absent"}, {"positional"},
			{"-since=soon"}, {"-until=soon"}, {"-by=mistake"}, {"-h"}, {"--help"}, {"-unknown"}, {"-top=not-number"}, {"-json=wat"}, {"-by"},
		} {
			var stdout, stderr bytes.Buffer
			run := usageFixtureCommand(get, now)
			code := run(args, commandOutput(&stdout, &stderr))
			results = append(results, usageFixtureResult{Name: fmt.Sprintf("tokens %q", args), Status: code, Stdout: stdout.String(), Stderr: stderr.String()})
		}
		for _, body := range []string{"broken JSON", "offline"} {
			var stdout, stderr bytes.Buffer
			run := usageFixtureCommand(func(_ string, out io.Writer) error {
				if body == "offline" {
					return errors.New("fixture transport error")
				}
				_, err := io.WriteString(out, body)
				return err
			}, now)
			code := run(nil, commandOutput(&stdout, &stderr))
			results = append(results, usageFixtureResult{Name: body, Status: code, Stdout: stdout.String(), Stderr: stderr.String()})
		}
		for _, test := range []struct {
			name string
			args []string
		}{{"table write", nil}, {"note write", nil}, {"JSON write", []string{"-json"}}} {
			var stdout, stderr bytes.Buffer
			count := 0
			emit := func(output factory.CommandOutput) (int, error) {
				if len(output.Stdout) != 0 {
					count++
					if (test.name != "note write" && count == 1) || (test.name == "note write" && bytes.HasPrefix(output.Stdout, []byte("Cost is an estimate"))) {
						return 0, errors.New("fixture write error")
					}
				}
				return commandOutput(&stdout, &stderr)(output)
			}
			code := usageFixtureCommand(get, now)(test.args, emit)
			results = append(results, usageFixtureResult{Name: test.name, Status: code, Stdout: stdout.String(), Stderr: stderr.String()})
		}
		folded, err := st.rollUpUsage(t.Context(), now)
		if err != nil || folded != 2 {
			t.Fatalf("rollup: %d, %v", folded, err)
		}
		request("tokens after fold", admin, "GET", "/tokens?by=day,model", "")
		foldRows, err := st.db.Query(`SELECT uid, at, calls, cost FROM llm_usage WHERE uid LIKE 'day:%' ORDER BY at`)
		if err != nil {
			t.Fatal(err)
		}
		defer foldRows.Close()
		for foldRows.Next() {
			var uid, at string
			var calls int
			var cost sql.NullFloat64
			if err := foldRows.Scan(&uid, &at, &calls, &cost); err != nil {
				t.Fatal(err)
			}
			results = append(results, usageFixtureResult{Name: uid, Status: calls, Stdout: at, Stderr: fmt.Sprint(cost)})
		}
		if err := foldRows.Err(); err != nil {
			t.Fatal(err)
		}
		var calls []string
		refuse := ""
		accounts := `[ {"id":"one","name":"One","provider":"claude","priority":0,"disabled":false,"windows":[]}, {"id":"two","name":"Two","provider":"claude","priority":1,"disabled":false,"windows":[]} ]`
		client := &http.Client{Transport: usageFixtureTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("Origin") != "" || r.URL.Host != "router.example" {
				t.Errorf("wrong router request: %s %v", r.URL, r.Header)
			}
			rec := httptest.NewRecorder()
			path := r.Method + " " + r.URL.Path
			calls = append(calls, path)
			switch path {
			case "GET /admin/usage":
				_, _ = fmt.Fprintf(rec, `{"generated_at":%d,"accounts":%s}`, now.Unix(), accounts)
			case "POST /admin/priority", "POST /admin/accounts/remove":
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				_ = r.Body.Close()
				calls[len(calls)-1] += " " + string(raw)
				if refuse != "" && strings.Contains(string(raw), refuse) {
					rec.WriteHeader(http.StatusConflict)
					break
				}
				if path == "POST /admin/accounts/remove" {
					accounts = `[ {"id":"two","name":"Two","provider":"claude","priority":0,"disabled":false,"windows":[]} ]`
				}
				_, _ = io.WriteString(rec, `{"ok":true}`)
			default:
				t.Errorf("unexpected router request %q", path)
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		})}
		key := func(context.Context) (string, error) { return "fixture-key", nil }
		public := newServer(config{store: st, aiUsage: usage.RouterSource{URL: "http://router.example/admin/usage", Key: key, Client: client},
			routerAdmin: accountLogins{base: "http://router.example", key: key, client: client}}).routes()
		unavailable := newServer(config{}).routes()
		request("no spend store", unavailable, "GET", "/live/spend?as=admin", "")
		request("no usage router", unavailable, "GET", "/ai-usage?as=admin", "")
		request("no order router", unavailable, "POST", "/ai-usage/order", `{"sender":"admin","provider":"claude","accounts":["one"]}`)
		for _, path := range []string{"/live/spend", "/live/spend?as=other", "/live/spend?as=admin&days=9", "/live/spend?as=admin&segment=wrong",
			"/live/spend?as=admin", "/live/spend?as=admin&days=7&segment=product", "/live/spend?as=admin&days=all&segment=factory",
			"/ai-usage", "/ai-usage?as=other", "/ai-usage?as=admin"} {
			request(path, public, "GET", path, "")
		}
		for _, edit := range [][3]string{
			{"bad order", "/ai-usage/order", `{"extra":true}`},
			{"wrong owner", "/ai-usage/order", `{"sender":"other","provider":"claude","accounts":["two","one"]}`},
			{"wrong provider", "/ai-usage/order", `{"sender":"admin","provider":"wrong","accounts":["two","one"]}`},
			{"stale order", "/ai-usage/order", `{"sender":"admin","provider":"claude","accounts":["one"]}`},
			{"partly saved", "/ai-usage/order", `{"sender":"admin","provider":"claude","accounts":["two","one"]}`},
			{"save order", "/ai-usage/order", `{"sender":"admin","provider":"claude","accounts":["two","one"]}`},
			{"unlisted account", "/ai-usage/remove", `{"sender":"admin","provider":"claude","account":"missing"}`},
			{"refused removal", "/ai-usage/remove", `{"sender":"admin","provider":"claude","account":"one"}`},
			{"remove account", "/ai-usage/remove", `{"sender":"admin","provider":"claude","account":"one"}`},
		} {
			if edit[0] == "partly saved" || edit[0] == "refused removal" {
				refuse = `"account":"one"`
			}
			request(edit[0], public, "POST", edit[1], edit[2])
			refuse = ""
		}
		request("usage after removal", public, "GET", "/ai-usage?as=admin", "")
		results = append(results, usageFixtureResult{Name: "router trace", Stdout: strings.Join(calls, "\n")})
	})
	var encoded bytes.Buffer
	enc := json.NewEncoder(&encoded)
	enc.SetEscapeHTML(false)
	for _, result := range results {
		if err := enc.Encode(result); err != nil {
			t.Fatal(err)
		}
	}
	return encoded.Bytes()
}

func TestUsageWireFixtures(t *testing.T) {
	want, err := os.ReadFile("testdata/usage-wire.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	got := usageWireFixtures(t)
	wantLines := bytes.Split(want, []byte{'\n'})
	for index, line := range bytes.Split(got, []byte{'\n'}) {
		if index >= len(wantLines) {
			t.Fatalf("unexpected usage fixture: %s", line)
		}
		if !bytes.Equal(line, wantLines[index]) {
			t.Fatalf("usage fixture %d\ngot:  %s\nwant: %s", index+1, line, wantLines[index])
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatal("usage fixtures missing at the end")
	}
}
