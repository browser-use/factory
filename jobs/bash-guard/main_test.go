package main

import "testing"

func TestDecide(t *testing.T) {
	deny := `{"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", ` +
		`"permissionDecisionReason": "Blocked: ` + "`pkill` kills by name or pattern. Cleanup may only target verified " +
		"task-owned PIDs (look with `pgrep -a`, then `kill <numeric PID>` in a separate command) or an exact owned " +
		"service (`systemctl --user stop <unit>`). See AGENTS.md, Never." + `"}}` + "\n"
	for in, want := range map[string]string{
		`{"tool_name": "Bash", "tool_input": {"command": "pkill -f x"}}`:                  deny,
		`{"tool_input": {"command": "pkill -f x"}, "n": NaN, "m": [Infinity, -Infinity]}`: deny,
		`{"tool_input": {"command": "pkill -f x", "s": "NaN"}, "n": 1NaN}`:                "",
		`{"tool_input": {"command": "ls"}}`:                                               "",
		`{"tool_input": {"command": null}}`:                                               "",
		`{"tool_input": {"command": ["pkill"]}}`:                                          "",
		`{"tool_input": "pkill -f x"}`:                                                    "",
		`{"Tool_Input": {"command": "pkill -f x"}}`:                                       "",
		`["pkill -f x"]`: "",
		`not json`:       "",
		``:               "",
	} {
		if got := decide([]byte(in), func(string) bool { t.Fatal("asked for the session"); return false }); got != want {
			t.Errorf("decide(%s) = %q, want %q", in, got, want)
		}
	}
}

// Only the Factory main session runs admin commands; a kill is denied there too.
func TestDecideAdmin(t *testing.T) {
	isMain := func(session string) bool { return session == "main" }
	for in, denied := range map[string]bool{
		`{"session_id": "worker", "tool_input": {"command": "vercel env pull"}}`: true,
		`{"tool_input": {"command": "vercel env pull"}}`:                         true,
		`{"session_id": "main", "tool_input": {"command": "vercel env pull"}}`:   false,
		`{"session_id": "main", "tool_input": {"command": "pkill -f x"}}`:        true,
		`{"session_id": "main", "tool_input": {"command": "rsync -a / vm:x"}}`:   true,
		`{"session_id": "worker", "tool_input": {"command": "vercel ls"}}`:       false,
	} {
		if got := decide([]byte(in), isMain); (got != "") != denied {
			t.Errorf("decide(%s) = %q, want denied %v", in, got, denied)
		}
	}
}
