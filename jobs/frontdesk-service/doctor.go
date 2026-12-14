package frontdesk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The login doctor (`frontdesk-service logins-doctor [--dry-run]`, hourly from factory-login-doctor.timer) checks every login
// the factory depends on, each with a cheap read-only call that never signs in or out (connectors only Claude can call are
// judged by their last use in session transcripts, connectors.go), and tells Front desk about each one that has expired or
// expires within a day; Front desk renews it and posts a card only if it can't (skill front-desk, Sign-ins). Only claude has an
// end to read; every other login is told only once its check fails. Front desk is told
// only when a login changes state (ok to soon or expired, or soon to expired), so nothing repeats until the login is ok again.
// Secrets are never printed or logged: checks read only expiry fields and the status of a harmless call. Its
// state, ~/.local/state/logins/state.json, is what Settings shows (logins.go).

const (
	loginOK, loginSoon, loginExpired = "ok", "soon", "expired"
	loginUnknown                     = "unknown" // a connector only Claude can call, not used lately: shown, never told
	loginSoonWindow                  = 24 * 3600
	connectorLookback                = 3 * 24 * time.Hour
)

// loginResult is one check's answer; status "" means the login is not used here.
type loginResult struct{ status, detail string }

// loginState is one entry per login: status, detail, checked_at and told.
type loginState map[string]map[string]any

type loginCheck struct {
	name        string
	check       func(now float64, state loginState) loginResult
	breaks, how string
	quiet       bool // raises its own alert elsewhere, so Settings only
}

func istTime(t float64) string { return time.Unix(int64(t), 0).In(ist).Format("02 Jan, 15:04 IST") }

func byExpiry(expires, now float64) string {
	switch left := expires - now; {
	case left <= 0:
		return loginExpired
	case left < loginSoonWindow:
		return loginSoon
	}
	return loginOK
}

// command finds a CLI on PATH or, since the doctor's unit has the system PATH, in ~/.local/bin.
func command(home, name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if p := filepath.Join(home, ".local", "bin", name); fileExists(p) {
		return p
	}
	return ""
}

// runCLI runs a read-only CLI call and returns its output; failed names why it could not run at all (a missing command or a
// timeout), which makes the check unknown. The doctor's ~/.local/bin is put on PATH for CLIs that start node from there.
func runCLI(home, name string, args []string, env ...string) (out []byte, ok bool, failed string) {
	path := command(home, name)
	if path == "" {
		return nil, false, "FileNotFoundError"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // The executable and arguments come from fixed doctor probe definitions.
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(home, ".local", "bin")+":"+os.Getenv("PATH"), "NO_COLOR=1")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return out, false, "TimeoutExpired"
	case err != nil && !errors.As(err, &exit):
		return out, false, "OSError" // it could not start
	}
	return out, err == nil, ""
}

// runsOK reports whether a command ran cleanly, as runCLI does.
func runsOK(home, name string, args []string, env ...string) (ok bool, failed string) {
	_, ok, failed = runCLI(home, name, args, env...)
	return ok, failed
}

// cli is a login checked by a harmless CLI call: who answers the call, or why it failed.
func cli(home, name string, args []string, who func(out []byte) string, env ...string) loginResult {
	out, ok, failed := runCLI(home, name, args, env...)
	switch {
	case failed == "FileNotFoundError":
		return loginResult{detail: "not used on this VM"}
	case failed != "":
		return loginResult{detail: "check failed: " + failed}
	}
	if account := who(out); ok && account != "" {
		return loginResult{status: loginOK, detail: "signed in as " + account}
	}
	return loginResult{status: loginExpired, detail: "not signed in"}
}

func match(re string) func([]byte) string {
	r := regexp.MustCompile(re)
	return func(out []byte) string {
		if m := r.FindSubmatch(out); m != nil {
			return string(m[1])
		}
		return ""
	}
}

func httpStatus(url string) int {
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return 0
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func ago(t, now float64) string {
	switch d := time.Duration(now-t) * time.Second; {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
}

// fresh is a login judged by when a job last succeeded with it, from the mtime of the file the job writes on success.
func fresh(path string, within, now float64) (status string, at float64) {
	info, err := os.Stat(path)
	if err != nil {
		return "", 0
	}
	at = float64(info.ModTime().Unix())
	if now-at > within {
		return loginExpired, at
	}
	return loginOK, at
}

func loginChecks(registrations []Registration, home string) []loginCheck {
	uses := connectorUses(home)
	return []loginCheck{
		{"claude", func(now float64, state loginState) loginResult {
			r := cli(home, "claude", []string{"auth", "status"}, func(out []byte) string {
				var st struct {
					LoggedIn bool   `json:"loggedIn"`
					Email    string `json:"email"`
				}
				if json.Unmarshal(out, &st) != nil || !st.LoggedIn {
					return ""
				}
				return st.Email
			})
			if r.status != loginOK {
				return r
			}
			// only the end of the sign-in is read, never a token
			var creds struct {
				OAuth struct {
					RefreshExpiresAt float64 `json:"refreshTokenExpiresAt"`
				} `json:"claudeAiOauth"`
			}
			raw, _ := os.ReadFile(filepath.Join(home, ".claude", ".credentials.json")) //nolint:gosec // The Claude credentials path comes from the operator home.
			if json.Unmarshal(raw, &creds) == nil && creds.OAuth.RefreshExpiresAt > 0 {
				expires := creds.OAuth.RefreshExpiresAt / 1000
				r.status, r.detail = byExpiry(expires, now), r.detail+"; sign-in ends "+istTime(expires)
			}
			return r
		}, "every Claude session here stops, the factory with it", "sign Claude Code in again on factory-host", false},
		{"exe-dev", func(float64, loginState) loginResult {
			return cli(home, "ssh", []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=20", "vm-inventory", "whoami"},
				match(`Email Address:\s*(\S+)`))
		}, "no task VM can be made or reached", "add the factory's key to the company exe.dev account again", false},
		{"github", func(float64, loginState) loginResult {
			ok, failed := runsOK(home, "gh", []string{"api", "repos/" + cloudRepo, "-q", ".name"}, ghEnv()...)
			if failed != "" {
				return loginResult{detail: "check failed: " + failed}
			}
			if ok {
				return loginResult{status: loginOK, detail: ghHost() + " answers"}
			}
			return loginResult{status: loginExpired, detail: "the GitHub integration does not answer"}
		}, "no session can push, open PRs or merge", "reconnect the GitHub integration in exe.dev", false},
		{"github-cli", func(float64, loginState) loginResult {
			// the plain CLI, the fallback when the integration fails, asked who it is; GH_HOST would point it at the integration
			return cli(home, "gh", []string{"api", "user", "--jq", ".login"}, match(`^(\S+)`), "GH_HOST=github.com")
		}, "no fallback when the exe.dev GitHub integration fails", "sign the GitHub CLI in again on factory-host", false},
		{"codex", func(float64, loginState) loginResult {
			switch code := httpStatus(llmOrigin + "/v1/models"); code {
			case 0:
				return loginResult{status: loginExpired, detail: "chatgpt-llm answers None"}
			case http.StatusOK:
			default:
				return loginResult{status: loginExpired, detail: fmt.Sprintf("chatgpt-llm answers %d", code)}
			}
			return loginResult{status: loginOK, detail: "chatgpt-llm answers"}
		}, "Codex reviews and background threads stop", "reconnect the chatgpt-llm integration in exe.dev", false},
		{"vercel", func(float64, loginState) loginResult {
			// the token renews itself on use, so only a failed call means the sign-in is gone
			r := cli(home, "vercel", []string{"whoami", "--no-color"}, match(`(?m)^([a-z0-9][a-z0-9-]{0,47})\s*$`))
			if r.status == loginOK {
				r.detail += "; the token renews itself"
			}
			return r
		}, "Vercel deploys and checks stop", "sign the Vercel CLI in again on factory-host", false},
		{"cloudflare", func(float64, loginState) loginResult {
			whoami := func() loginResult {
				return cli(home, "wrangler", []string{"whoami", "--json"}, func(out []byte) string {
					var st struct {
						LoggedIn bool   `json:"loggedIn"`
						Email    string `json:"email"`
					}
					if json.Unmarshal(out, &st) != nil || !st.LoggedIn {
						return ""
					}
					return st.Email
				})
			}
			// the hourly check lands seconds after the hourly token ends, and the call that renews it can read signed out once
			r := whoami()
			if r.status == loginExpired {
				if again := whoami(); again.status == loginOK {
					r = again
				}
			}
			if r.status == loginOK {
				// the OAuth token lasts an hour and renews itself on use; its end is read only for the detail
				if expires := wranglerExpiry(home); expires > 0 {
					r.detail += "; the token renews itself, this one ends " + istTime(expires)
				}
			}
			return r
		}, "wrangler deploys and R2 checks stop", "sign wrangler in again on factory-host", false},
		{"r2", func(now float64, state loginState) loginResult {
			// factory-litestream-check touches last-ok on every healthy pass and raises its own alert, so this only shows it
			status, at := fresh(filepath.Join(home, ".local", "state", "litestream", "last-ok"), 900, now)
			switch status {
			case "":
				return loginResult{detail: "not used on this VM"}
			case loginOK:
				return loginResult{status: loginOK, detail: "tasks.db backup healthy " + ago(at, now)}
			}
			return loginResult{status: loginExpired, detail: "tasks.db backup last healthy " + ago(at, now)}
		}, "", "", true},
		{"datadog", func(now float64, state loginState) loginResult {
			// factory-logs saves its positions only after the intake takes a batch, and logs never stop for long
			status, at := fresh(filepath.Join(home, ".local", "state", "factory-logs", "positions.json"), 1800, now)
			if status == "" {
				return uses.result("Datadog", now)
			}
			intake := "factory-logs intake took logs " + ago(at, now)
			if status == loginExpired {
				return loginResult{status: loginExpired, detail: intake}
			}
			r := uses.result("Datadog", now)
			if r.status == loginExpired {
				return loginResult{status: loginExpired, detail: r.detail + "; " + intake}
			}
			return loginResult{status: loginOK, detail: intake + "; " + r.detail}
		}, "factory logs stop reaching Datadog, and sessions cannot read Datadog", "Factory main reconnects the exe.dev integration datadog-mcp (ssh vm-inventory integrations edit datadog-mcp --reconnect, sign-in as Admin through Front desk)", false},
		{"grafana", func(now float64, state loginState) loginResult {
			return uses.result("grafana", now)
		}, "sessions cannot read Grafana", "reconnect the Grafana connector in Claude Code", false},
		{"crosstalk", func(float64, loginState) loginResult {
			return crosstalkHealth(crosstalkURL + "/healthz")
		}, "crosstalk traffic cannot be delivered", "check the configured crosstalk broker", false},
	}
}

func wranglerExpiry(home string) float64 {
	raw, err := os.ReadFile(filepath.Join(home, ".config", ".wrangler", "config", "default.toml")) //nolint:gosec // The Wrangler config path comes from the operator home.
	if err != nil {
		return 0
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		key, value, _ := strings.Cut(sc.Text(), "=")
		if strings.TrimSpace(key) != "expiration_time" {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if t, err := time.Parse("2006-01-02T15:04:05", value[:min(19, len(value))]); err == nil {
			return float64(t.Unix())
		}
	}
	return 0
}

func (s loginState) entry(name string) map[string]any {
	if s[name] == nil {
		s[name] = map[string]any{}
	}
	return s[name]
}

// tellLogin reports whether a login going from old to new is told to Front desk: when it turns bad and was not told since it
// was last ok, or goes from soon to expired. Unknown changes nothing.
func tellLogin(old, new string, told bool) bool {
	if new != loginSoon && new != loginExpired {
		return false
	}
	return old == loginSoon && new == loginExpired || !told && old != new && (old != loginExpired || new != loginSoon)
}

type loginDoctor struct {
	statePath string
	checks    []loginCheck
	tell      func(name, status, detail, breaks, how string, now float64) error // queues a message to Front desk
}

func newLoginDoctor(registrations []Registration, home string) *loginDoctor {
	return &loginDoctor{
		statePath: filepath.Join(home, ".local", "state", "logins", "state.json"),
		checks:    loginChecks(registrations, home),
		tell: func(name, status, detail, breaks, how string, now float64) error {
			text := fmt.Sprintf("The %s sign-in is %s: %s. If it is not renewed: %s. To renew: %s (skill front-desk, Sign-ins).", name, status, detail, breaks, how)
			st, err := openHomeStore(registrations, context.Background(), home)
			if err != nil {
				return err
			}
			defer func() { _ = st.close() }()
			return st.addMessage(context.Background(), primaryAdminLogin, InboxLine{
				ID: fixedID(fmt.Sprintf("login-%s-%s-%d", name, status, int64(now))), At: time.Now().In(ist), Sender: "login-doctor", Text: text,
			})
		},
	}
}

// run checks every login and tells Front desk of changes unless dry; it returns one report line per login.
func (d *loginDoctor) run(dry bool, now float64) ([]string, error) {
	state := loginState{}
	if raw, err := os.ReadFile(d.statePath); err == nil {
		_ = json.Unmarshal(raw, &state)
	}
	var report []string
	checked := map[string]bool{}
	for _, c := range d.checks {
		checked[c.name] = true
		r := c.check(now, state)
		status, detail := r.status, r.detail
		shown := status
		if shown == "" {
			shown = "skipped"
		}
		report = append(report, fmt.Sprintf("%-11s %-8s %s", c.name, shown, detail))
		if status == "" { // not used on this VM: no row in Settings
			delete(state, c.name)
			continue
		}
		entry := state.entry(c.name)
		if dry {
			continue
		}
		old, _ := entry["status"].(string)
		told, _ := entry["told"].(bool)
		if !c.quiet && tellLogin(old, status, told) {
			if err := d.tell(c.name, status, detail, c.breaks, c.how, now); err != nil {
				fmt.Fprintf(os.Stderr, "%s: Front desk not told: %v\n", c.name, err)
				continue // the old state stays, so the next run tries again
			}
			entry["told"] = true
		}
		if status == loginOK {
			delete(entry, "told")
		}
		entry["status"], entry["detail"], entry["checked_at"] = status, detail, now
	}
	// a login the doctor no longer checks leaves the state, so Settings never shows a stale row
	for name := range state {
		if !checked[name] {
			delete(state, name)
		}
	}
	if dry {
		return report, nil
	}
	raw, _ := json.MarshalIndent(state, "", " ") //nolint:errchkjson // On a non-finite timestamp, the state file is replaced with empty contents, as before.
	if err := os.MkdirAll(filepath.Dir(d.statePath), 0o750); err != nil {
		return report, err
	}
	tmp := d.statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return report, err
	}
	return report, os.Rename(tmp, d.statePath)
}

func crosstalkHealth(url string) loginResult {
	client := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	unavailable := loginResult{status: loginExpired, detail: "crosstalk broker does not answer"}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return unavailable
	}
	resp, err := client.Do(req)
	if err != nil {
		return unavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return loginResult{status: loginExpired, detail: fmt.Sprintf("crosstalk /healthz answers %d", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16))
	if err != nil || len(body) == 16 || strings.TrimSpace(string(body)) != "ok" {
		return unavailable
	}
	return loginResult{status: loginOK, detail: "crosstalk broker answers"}
}
