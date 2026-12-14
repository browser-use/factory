// Command bash-guard is a PreToolUse hook that denies unscoped process kills, copies of /, home or an empty path, and
// admin AWS, Vercel and exe.dev commands outside the designated admin session.
//
// It reads the hook JSON on stdin and walks the commands in the shell text, so words in a commit message, a grep or a
// heredoc never match. Build it with go build and invoke the binary from a PreToolUse shell hook.
// FACTORY_ADMIN_AGENT sets the designated Claude agent name (default "Factory main"). This protects against accidents,
// not adversaries: it cannot see inside script files or interpreter one-liners.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

const rule = "Cleanup may only target verified task-owned PIDs (look with `pgrep -a`, then `kill <numeric PID>` in a " +
	"separate command) or an exact owned service (`systemctl --user stop <unit>`). See AGENTS.md, Never."

func main() {
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		return
	}
	if out := decide(in, factoryMain); out != "" {
		fmt.Print(out)
	}
}

// decide returns the hook's answer to one hook input: a deny decision, or nothing to let the command run.
func decide(in []byte, isMain func(session string) bool) string {
	// Exact keys, as the hook sends them; anything else is not a shell command to judge.
	var hook, input map[string]json.RawMessage
	var command string
	if json.Unmarshal(in, &hook) != nil && json.Unmarshal(pythonJSON(in), &hook) != nil ||
		json.Unmarshal(hook["tool_input"], &input) != nil || json.Unmarshal(input["command"], &command) != nil {
		return ""
	}
	reason, why := check(command, 0), rule
	if reason == "" {
		reason, why = checkCopy(command), copyRule
	}
	if reason == "" {
		var session string
		json.Unmarshal(hook["session_id"], &session) //nolint:errcheck // a missing id is no session
		reason, why = checkAdmin(command), adminRule
		if reason == "" || isMain(session) {
			return ""
		}
	}
	var text bytes.Buffer
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false)
	if err := enc.Encode("Blocked: " + reason + ". " + why); err != nil {
		return ""
	}
	return `{"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", ` +
		`"permissionDecisionReason": ` + string(bytes.TrimSuffix(text.Bytes(), []byte("\n"))) + "}}\n"
}

// pythonJSON turns the NaN, Infinity and -Infinity that Python's json module reads, and Go's does not, into 0 outside
// strings. The spaces keep text that Python rejects, such as 1NaN, invalid.
func pythonJSON(in []byte) []byte {
	var out []byte
	inString, escaped := false, false
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		default:
			if n := nonFinite(in[i:]); n > 0 {
				out = append(out, " 0 "...)
				i += n - 1
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// nonFinite is the length of the NaN, Infinity or -Infinity at the start of b, or 0.
func nonFinite(b []byte) int {
	for _, token := range []string{"NaN", "Infinity", "-Infinity"} {
		if bytes.HasPrefix(b, []byte(token)) {
			return len(token)
		}
	}
	return 0
}
