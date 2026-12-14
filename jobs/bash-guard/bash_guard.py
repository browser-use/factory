"""PreToolUse hook: denies unscoped process kills before the shell sees them.

Reads the hook JSON on stdin and walks the commands in the shell text, so words in a commit message, a grep or a
heredoc never match. Run by Claude Code (managed settings) and Codex; it needs only the standard library.
A guard against accidents, not an adversary: it cannot see inside script files or interpreter one-liners.
"""
import json
import os
import re
import sys

KILLERS = {"pkill", "killall", "killall5", "skill"}
FINDERS = {"pgrep", "pidof", "ps", "lsof", "fuser", "ss"}
SHELLS = {"bash", "sh", "dash", "zsh", "ksh"}
RESERVED = {"if", "then", "elif", "else", "while", "until", "do", "!", "{", "time", "coproc"}
# Commands that run the rest of their arguments, with the flags that take a value.
WRAPPERS = {
    "sudo": "ugphCDRTUrt", "doas": "uC", "env": "uCS", "nice": "n", "ionice": "cnp", "timeout": "sk", "nohup": "",
    "setsid": "", "stdbuf": "ioe", "exec": "a", "command": "", "builtin": "", "busybox": "", "chronic": "", "unbuffer": "",
}
XARGS_VALUE_FLAGS = "IiEeLlnPsda"
SSH_VALUE_FLAGS = "BbcDEeFIiJLlmOoPpQRSWw"
RULE = (
    "Cleanup may only target verified task-owned PIDs (look with `pgrep -a`, then `kill <numeric PID>` in a separate "
    "command) or an exact owned service (`systemctl --user stop <unit>`). See AGENTS.md, Never."
)
# Only when the shell text cannot be parsed. Bash would reject that text too, so the cost of a false match is small.
FALLBACK = re.compile(
    r"""(^|[\s;&|(`'"])(\S*/)?(pkill|killall|killall5|skill)\s"""
    r"""|\bkill\s+(-\S+\s+)*-1\b|\bkill\s[^;&|]*(\$\(|`)\s*(pgrep|pidof|ps|lsof)\b|\bxargs\b[^;&|]*\bkill\b"""
)


class Word:
    def __init__(self):
        self.text = ""
        self.literal = True  # False once the word holds an expansion, whose value is unknown here


class Cmd:
    def __init__(self, prev=None):
        self.words = []
        self.stdin = []  # heredoc and here-string text
        self.prev = prev  # the pipeline stage feeding this one


class Parser:
    """Flattens shell text into simple commands, including those in substitutions, subshells and loops."""

    def __init__(self, text):
        self.s = text
        self.i = 0
        self.cmds = []
        self.cmd = self.new_cmd()
        self.word = None
        self.skip_word = False  # the next word is a redirect target
        self.take_word = None  # "herestring", or a heredoc awaiting its delimiter
        self.heredocs = []
        self.quoted = False
        self.parens = 0

    def clear_pipeline(self):
        c = self.cmd
        while c is not None:
            c.words = []
            c = c.prev

    def new_cmd(self, prev=None):
        c = Cmd(prev)
        self.cmds.append(c)
        return c

    def run(self):
        s = self.s
        while self.i < len(s):
            ch = s[self.i]
            if ch in " \t":
                self.i += 1
                self.end_word()
            elif ch == "\n":
                self.i += 1
                self.end_word()
                self.read_heredocs()
                self.cmd = self.new_cmd()
            elif ch == "#" and self.word is None:
                end = s.find("\n", self.i)
                self.i = len(s) if end < 0 else end
            elif ch in ";()":
                self.i += 1
                self.end_word()
                self.parens += {"(": 1, ")": -1}.get(ch, 0)
                if self.parens < 0:  # no ( opened this: it ends a case pattern, whose words are not commands
                    self.parens = 0
                    self.clear_pipeline()
                self.cmd = self.new_cmd()
            elif ch == "|":
                self.pipe()
            elif ch == "&":
                self.ampersand()
            elif ch in "<>":
                self.redirect(ch)
            else:
                self.word_part(ch)
        self.end_word()
        self.read_heredocs()
        return self.cmds

    def buf(self):
        if self.word is None:
            self.word = Word()
        return self.word

    def end_word(self):
        w, self.word = self.word, None
        if w is None:
            return
        if self.take_word == "herestring":
            self.cmd.stdin.append(w.text)
        elif self.take_word:
            self.heredocs.append((self.take_word[0], self.take_word[1], w.text, self.quoted))
        elif not self.skip_word:
            self.cmd.words.append(w)
        self.take_word = None
        self.skip_word = False
        self.quoted = False

    def pipe(self):
        self.end_word()
        was_or = self.s.startswith("||", self.i)
        self.i += 2 if was_or or self.s.startswith("|&", self.i) else 1
        prev = self.cmd
        self.cmd = self.new_cmd(None if was_or else prev)

    def ampersand(self):
        if self.s.startswith("&>", self.i):
            self.end_word()
            self.i += 1
            return
        self.end_word()
        self.i += 2 if self.s.startswith("&&", self.i) else 1
        self.cmd = self.new_cmd()

    def redirect(self, ch):
        s = self.s
        if self.word is not None and self.word.literal and self.word.text.isdigit():
            self.word = None  # the fd in 2>file
        self.end_word()
        if s.startswith("<<<", self.i):
            self.i += 3
            self.take_word = "herestring"
        elif s.startswith("<<", self.i):
            self.i += 2
            strip = s.startswith("-", self.i)
            self.i += 1 if strip else 0
            self.take_word = (self.cmd, strip)
        elif s.startswith("<(", self.i) or s.startswith(">(", self.i):
            self.i += 1  # process substitution: its "(" starts a new command
        else:
            self.i += 1
            if s[self.i : self.i + 1] in (">", "&", "|"):
                self.i += 1
            self.skip_word = True

    def word_part(self, ch):
        s = self.s
        w = self.buf()
        if ch == "\\":
            if s.startswith("\\\n", self.i):
                if not w.text:
                    self.word = None
            else:
                w.text += s[self.i + 1 : self.i + 2]
            self.i += 2
        elif ch == "'":
            end = self.closing("'", self.i + 1)
            w.text += s[self.i + 1 : end]
            self.quoted = True
            self.i = end + 1
        elif s.startswith("$'", self.i):
            end = self.i + 2
            while s[end : end + 1] != "'":
                if end >= len(s):
                    raise ValueError("unterminated quote")
                end += 2 if s[end] == "\\" else 1
            w.text += s[self.i + 2 : end]
            self.quoted = True
            self.i = end + 1
        elif ch == '"':
            self.quoted = True
            self.double_quoted(w)
        elif ch == "$" or ch == "`":
            self.expansion(w)
        else:
            w.text += ch
            self.i += 1

    def double_quoted(self, w):
        s = self.s
        self.i += 1
        while True:
            if self.i >= len(s):
                raise ValueError("unterminated quote")
            ch = s[self.i]
            if ch == '"':
                self.i += 1
                return
            if ch == "\\":
                next_ch = s[self.i + 1 : self.i + 2]
                w.text += next_ch if next_ch in ('"', "\\", "$", "`") else "\\" + next_ch
                self.i += 2
            elif ch == "$" or ch == "`":
                self.expansion(w)
            else:
                w.text += ch
                self.i += 1

    def expansion(self, w):
        """Consumes $x, ${x}, $(cmd) or `cmd`; the commands inside run, so they are parsed too."""
        s, start = self.s, self.i
        if s[start] == "`":
            end = start + 1
            while s[end : end + 1] != "`":
                if end >= len(s):
                    raise ValueError("unterminated backtick")
                end += 2 if s[end] == "\\" else 1
            self.cmds.extend(Parser(s[start + 1 : end].replace("\\`", "`")).run())
            end += 1
        elif s.startswith("$(", start):
            end = self.closing_paren(start + 2)
            self.cmds.extend(Parser(s[start + 2 : end]).run())
            end += 1
        elif s.startswith("${", start):
            end = self.parameter_end(start + 2)
        else:
            m = re.compile(r"\$(\w+|[!@#*?$-])?").match(s, start)
            end = m.end()
            if not m.group(1):  # a lone $ is a literal
                w.text += "$"
                self.i = end
                return
        w.text += s[start:end]
        w.literal = False
        self.i = end

    def parameter_end(self, i):
        """The index just past the } of a ${ whose body starts at i; a default value can hold a substitution."""
        s = self.s
        while i < len(s):
            if s[i] == "\\":
                i += 2
            elif s[i] == "}":
                return i + 1
            elif s.startswith("${", i):
                i = self.parameter_end(i + 2)
            elif s.startswith("$(", i):
                end = self.closing_paren(i + 2)
                self.cmds.extend(Parser(s[i + 2 : end]).run())
                i = end + 1
            else:
                i += 1
        raise ValueError("unterminated ${")

    def closing(self, ch, start):
        end = self.s.find(ch, start)
        if end < 0:
            raise ValueError("unterminated " + ch)
        return end

    def closing_paren(self, i):
        """The index of the ) closing a $( whose body starts at i, honouring quotes, nesting and heredocs."""
        s, depth = self.s, 1
        while i < len(s):
            ch = s[i]
            if ch == "\\":
                i += 2
                continue
            if ch == "'":
                i = self.closing("'", i + 1)
            elif ch == '"':
                i = self.closing_dquote(i + 1)
            elif ch == "<" and s.startswith("<<", i) and not s.startswith("<<<", i):
                i = self.skip_heredoc(i + 2)
                continue
            elif ch == "(":
                depth += 1
            elif ch == ")":
                depth -= 1
                if depth == 0:
                    return i
            i += 1
        raise ValueError("unterminated $(")

    def closing_dquote(self, i):
        s = self.s
        while i < len(s):
            if s[i] == "\\":
                i += 2
            elif s[i] == '"':
                return i
            elif s.startswith("$(", i):
                i = self.closing_paren(i + 2) + 1
            else:
                i += 1
        raise ValueError("unterminated quote")

    def skip_heredoc(self, i):
        """From just after <<, returns the index just past the heredoc's terminator line."""
        m = re.compile(r"-?[ \t]*(?:'([^']*)'|\"([^\"]*)\"|\\?([^\s;&|()<>]+))").match(self.s, i)
        if not m:
            return i
        delim = next(g for g in m.groups() if g is not None)
        end = re.compile(r"^[ \t]*" + re.escape(delim) + r"[ \t]*$", re.M).search(self.s, m.end())
        return end.end() if end else m.end()

    def read_heredocs(self):
        for cmd, strip, delim, quoted in self.heredocs:
            lines = []
            while self.i < len(self.s):
                end = self.s.find("\n", self.i)
                end = len(self.s) if end < 0 else end
                line = self.s[self.i : end]
                self.i = min(end + 1, len(self.s))
                if (line.lstrip("\t") if strip else line) == delim:
                    break
                lines.append(line)
            body = "\n".join(lines)
            cmd.stdin.append(body)
            if not quoted:  # substitutions in an unquoted heredoc run
                sub = Parser('"' + body.replace('"', '\\"') + '"')
                self.cmds.extend(sub.run())
        self.heredocs = []


def resolve(words):
    """Returns (command name, argument words), past reserved words, assignments and wrappers like sudo or timeout."""
    i = 0
    while i < len(words):
        text = words[i].text
        if text in RESERVED or re.match(r"\w+\+?=", text):
            i += 1
            continue
        name = os.path.basename(text)
        if name not in WRAPPERS:
            return name, words[i + 1 :]
        i += 1
        if name == "command" and any(w.text in ("-v", "-V") for w in words[i:]):
            return name, words[i:]
        while i < len(words) and words[i].text.startswith("-"):
            flag = words[i].text
            i += 1
            if len(flag) == 2 and flag[1] in WRAPPERS[name]:
                i += 1
        if name == "timeout" and i < len(words):
            i += 1  # the duration
    return "", []


def after_flags(args, value_flags):
    """Index of the first argument after the flags of a getopt-style command."""
    i = 0
    while i < len(args) and args[i].text.startswith("-") and len(args[i].text) > 1:
        flag = args[i].text
        i += 1
        if flag == "--":
            break
        if flag.startswith("--"):
            continue
        for pos, ch in enumerate(flag[1:], 1):
            if ch in value_flags:
                if pos == len(flag) - 1:
                    i += 1
                break
    return i


def judge_kill(args, script_has_finder):
    texts = [a.text for a in args]
    if any(t in ("-0", "-l", "-L", "--list", "--table") for t in texts):
        return None  # a liveness check or a signal list; nothing is signalled
    if "-1" in texts:
        return "`kill -1` can signal every process"
    targets, flags_done, i = [], False, 0
    while i < len(args):
        a = args[i]
        i += 1
        if not flags_done and a.text == "--":
            flags_done = True
        elif not flags_done and a.text in ("-s", "-n", "--signal"):
            i += 1
        elif flags_done or not a.text.startswith("-"):
            targets.append(a)
    for t in targets:
        if t.literal and t.text == "0":
            return "`kill 0` signals this shell's whole process group"
        if not t.literal and t.text != "$!" and script_has_finder:
            return "a kill of a variable or substitution beside pgrep, ps or similar may hit unverified PIDs"
    return None


def judge(cmd, has_finder, depth):
    name, args = resolve(cmd.words)
    if name in KILLERS:
        return "`%s` kills by name or pattern" % name
    if name == "kill":
        return judge_kill(args, has_finder)
    if name == "fuser" and any(re.match(r"-[a-zA-Z]*k", a.text) for a in args):
        return "`fuser -k` kills whatever holds the file or port"
    if name == "xargs":
        rest = args[after_flags(args, XARGS_VALUE_FLAGS) :]
        inner, _ = resolve(rest)
        if inner == "kill" or inner in KILLERS:
            return "`xargs %s` kills PIDs that nobody verified" % inner
        return judge_words(rest, has_finder, depth)
    if name == "find":
        for i, a in enumerate(args):
            if a.text in ("-exec", "-execdir", "-ok", "-okdir"):
                rest = args[i + 1 :]
                if resolve(rest)[0] == "kill":
                    return "`find -exec kill` kills PIDs that nobody verified"
                reason = judge_words(rest, has_finder, depth)
                if reason:
                    return reason
        return None
    if name in ("eval", "watch"):
        return check(" ".join(a.text for a in args), depth + 1)
    if name == "systemctl":
        texts = [a.text for a in args]
        for verb in ("stop", "restart", "kill"):
            if verb in texts and any(re.search(r"[*?\[]", t) for t in texts[texts.index(verb) + 1 :]):
                return "`systemctl %s` needs an exact unit, not a glob" % verb
        return None
    if name in SHELLS:
        for i, a in enumerate(args):
            if re.fullmatch(r"-[a-zA-Z]*c[a-zA-Z]*", a.text) and i + 1 < len(args):
                return check(args[i + 1].text, depth + 1)
        if any(not a.text.startswith("-") for a in args):
            return None  # a script file: out of sight
        return judge_stdin(cmd, depth)
    if name == "ssh":
        rest = args[after_flags(args, SSH_VALUE_FLAGS) :]
        if len(rest) > 1:
            remote = " ".join(a.text for a in rest[1:])
            reason = check(remote, depth + 1)
            if reason:
                return reason
            try:
                remote_cmds = Parser(remote).run()
            except ValueError:  # the VM's shell rejects it too
                return None
            # `ssh vm 'cd x; bash -s' <<EOF`: the heredoc runs on the VM
            return judge_stdin(cmd, depth) if any(resolve(c.words)[0] in SHELLS for c in remote_cmds) else None
        return judge_stdin(cmd, depth)
    return None


def judge_words(words, has_finder, depth):
    c = Cmd()
    c.words = words
    return judge(c, has_finder, depth)


def judge_stdin(cmd, depth):
    """Text fed to a shell runs as commands: a heredoc, a here-string, or an echo or cat piped in."""
    for text in cmd.stdin:
        reason = check(text, depth + 1)
        if reason:
            return reason
    prev = cmd.prev
    if prev is None:
        return None
    for text in prev.stdin:
        reason = check(text, depth + 1)
        if reason:
            return reason
    if resolve(prev.words)[0] in ("echo", "printf"):
        return check(" ".join(w.text for w in resolve(prev.words)[1]), depth + 1)
    return None


def check(text, depth=0):
    """Returns why the shell text must not run, or None."""
    if depth > 8:
        return "shell text nested too deeply to check" if FALLBACK.search(text) else None
    try:
        cmds = Parser(text).run()
        has_finder = any(resolve(c.words)[0] in FINDERS for c in cmds)
        for c in cmds:
            reason = judge(c, has_finder, depth)
            if reason:
                return reason
    except Exception:  # a crash would let the command run
        if FALLBACK.search(text):
            return "shell text that cannot be parsed appears to kill by pattern"
    return None


def main():
    try:
        command = json.load(sys.stdin)["tool_input"]["command"]
    except (ValueError, KeyError, TypeError):
        return
    reason = check(command) if isinstance(command, str) else None
    if reason:
        print(json.dumps({"hookSpecificOutput": {
            "hookEventName": "PreToolUse",
            "permissionDecision": "deny",
            "permissionDecisionReason": "Blocked: %s. %s" % (reason, RULE),
        }}))


if __name__ == "__main__":
    main()
