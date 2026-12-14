package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	killers  = set("pkill", "killall", "killall5", "skill")
	finders  = set("pgrep", "pidof", "ps", "lsof", "fuser", "ss")
	shells   = set("bash", "sh", "dash", "zsh", "ksh")
	reserved = set("if", "then", "elif", "else", "while", "until", "do", "!", "{", "time", "coproc")
	// Commands that run the rest of their arguments, with the flags that take a value.
	wrappers = map[string]string{
		"sudo": "ugphCDRTUrt", "doas": "uC", "env": "uCS", "nice": "n", "ionice": "cnp", "timeout": "sk", "nohup": "",
		"setsid": "", "stdbuf": "ioe", "exec": "a", "command": "", "builtin": "", "busybox": "", "chronic": "", "unbuffer": "",
	}
)

const (
	xargsValueFlags = "IiEeLlnPsda"
	sshValueFlags   = "BbcDEeFIiJLlmOoPpQRSWw"
	// Python's \s, \S and \b, which the first version of this guard used: RE2's are ASCII only. A boundary is matched as
	// the text's edge or a non-word character, which the regexp then consumes; only whether it matches counts.
	space    = `\t\n\v\f\r \x1c-\x1f\x{85}\p{Z}`
	notSpace = `[^` + space + `]`
	isSpace  = `[` + space + `]`
	nonWord  = `[^\p{L}\p{N}_]`
	before   = `(?:^|` + nonWord + `)`
	after    = `(?:$|` + nonWord + `)`
	// a non-word character other than a command separator
	gap = `[^\p{L}\p{N}_;&|]`
)

// fallback is used only when the shell text cannot be parsed. Bash would reject that text too, so the cost of a false
// match is small.
var fallback = regexp.MustCompile(
	`(^|[` + space + `;&|(` + "`" + `'"])(` + notSpace + `*/)?(pkill|killall|killall5|skill)` + isSpace +
		`|` + before + `kill` + isSpace + `+(-` + notSpace + `+` + isSpace + `+)*-1` + after +
		`|` + before + `kill` + isSpace + `[^;&|]*(\$\(|` + "`" + `)` + isSpace + `*(pgrep|pidof|ps|lsof)` + after +
		`|` + before + `xargs(?:` + gap + `|` + gap + `[^;&|]*` + gap + `)kill` + after)

var (
	assignment = regexp.MustCompile(`^[\p{L}\p{N}_]+\+?=`)
	shellC     = regexp.MustCompile(`^-[a-zA-Z]*c[a-zA-Z]*$`)
	fuserK     = regexp.MustCompile(`^-[a-zA-Z]*k`)
	glob       = regexp.MustCompile(`[*?\[]`)
	heredocTag = regexp.MustCompile(`^-?[ \t]*(?:'([^']*)'|"([^"]*)"|\\?([^` + space + `;&|()<>]+))`)
)

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// syntaxError is text the shell would reject; a check of it falls back to the regexp.
type syntaxError string

type word struct {
	text    string
	literal bool // false once the word holds an expansion, whose value is unknown here
}

type cmd struct {
	words []*word
	stdin []string // heredoc and here-string text
	prev  *cmd     // the pipeline stage feeding this one
}

type heredoc struct {
	cmd    *cmd
	strip  bool
	delim  string
	quoted bool
}

// parser flattens shell text into simple commands, including those in substitutions, subshells and loops. It works on
// runes so that every index means what it did in the Python guard it replaced.
type parser struct {
	s        []rune
	i        int
	cmds     []*cmd
	cmd      *cmd
	word     *word
	skipWord bool // the next word is a redirect target
	// What the next word is, the later redirect winning: a here-string, or the delimiter of a heredoc feeding
	// heredocFor, which strips leading tabs when heredocTab is set.
	hereString bool
	heredocFor *cmd
	heredocTab bool
	heredocs   []heredoc
	quoted     bool
	parens     int
}

// parse returns the simple commands in text, or a syntaxError panic for text the shell would reject.
func parse(text string) []*cmd {
	p := &parser{s: []rune(text)}
	p.cmd = p.newCmd(nil)
	return p.run()
}

// tryParse is parse, with ok false for text the shell would reject.
func tryParse(text string) (cmds []*cmd, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, syntax := r.(syntaxError); !syntax {
				panic(r)
			}
			ok = false
		}
	}()
	return parse(text), true
}

func (p *parser) at(i int) rune {
	if i < 0 || i >= len(p.s) {
		return 0
	}
	return p.s[i]
}

// sub is s[i:j], clamped to the text like a Python slice.
func (p *parser) sub(i, j int) string {
	i, j = min(max(i, 0), len(p.s)), min(max(j, 0), len(p.s))
	if i >= j {
		return ""
	}
	return string(p.s[i:j])
}

func (p *parser) has(prefix string, i int) bool {
	if i < 0 || i > len(p.s) {
		return false
	}
	for _, r := range prefix {
		if i >= len(p.s) || p.s[i] != r {
			return false
		}
		i++
	}
	return true
}

// find is the index of r at or after start, or -1.
func (p *parser) find(r rune, start int) int {
	for i := max(start, 0); i < len(p.s); i++ {
		if p.s[i] == r {
			return i
		}
	}
	return -1
}

func (p *parser) clearPipeline() {
	for c := p.cmd; c != nil; c = c.prev {
		c.words = nil
	}
}

func (p *parser) newCmd(prev *cmd) *cmd {
	c := &cmd{prev: prev}
	p.cmds = append(p.cmds, c)
	return c
}

func (p *parser) run() []*cmd {
	for p.i < len(p.s) {
		switch ch := p.s[p.i]; {
		case ch == ' ' || ch == '\t':
			p.i++
			p.endWord()
		case ch == '\n':
			p.i++
			p.endWord()
			p.readHeredocs()
			p.cmd = p.newCmd(nil)
		case ch == '#' && p.word == nil:
			if end := p.find('\n', p.i); end < 0 {
				p.i = len(p.s)
			} else {
				p.i = end
			}
		case ch == ';' || ch == '(' || ch == ')':
			p.i++
			p.endWord()
			switch ch {
			case '(':
				p.parens++
			case ')':
				p.parens--
			}
			if p.parens < 0 { // no ( opened this: it ends a case pattern, whose words are not commands
				p.parens = 0
				p.clearPipeline()
			}
			p.cmd = p.newCmd(nil)
		case ch == '|':
			p.pipe()
		case ch == '&':
			p.ampersand()
		case ch == '<' || ch == '>':
			p.redirect()
		default:
			p.wordPart(ch)
		}
	}
	p.endWord()
	p.readHeredocs()
	return p.cmds
}

func (p *parser) buf() *word {
	if p.word == nil {
		p.word = &word{literal: true}
	}
	return p.word
}

func (p *parser) endWord() {
	w := p.word
	p.word = nil
	if w == nil {
		return
	}
	switch {
	case p.hereString:
		p.cmd.stdin = append(p.cmd.stdin, w.text)
	case p.heredocFor != nil:
		p.heredocs = append(p.heredocs, heredoc{p.heredocFor, p.heredocTab, w.text, p.quoted})
	case !p.skipWord:
		p.cmd.words = append(p.cmd.words, w)
	}
	p.hereString, p.heredocFor = false, nil
	p.skipWord = false
	p.quoted = false
}

func (p *parser) pipe() {
	p.endWord()
	wasOr := p.has("||", p.i)
	if wasOr || p.has("|&", p.i) {
		p.i += 2
	} else {
		p.i++
	}
	prev := p.cmd
	if wasOr {
		prev = nil
	}
	p.cmd = p.newCmd(prev)
}

func (p *parser) ampersand() {
	if p.has("&>", p.i) {
		p.endWord()
		p.i++
		return
	}
	p.endWord()
	if p.has("&&", p.i) {
		p.i += 2
	} else {
		p.i++
	}
	p.cmd = p.newCmd(nil)
}

func (p *parser) redirect() {
	if p.word != nil && p.word.literal && isDigits(p.word.text) {
		p.word = nil // the fd in 2>file
	}
	p.endWord()
	switch {
	case p.has("<<<", p.i):
		p.i += 3
		p.hereString, p.heredocFor = true, nil
	case p.has("<<", p.i):
		p.i += 2
		strip := p.has("-", p.i)
		if strip {
			p.i++
		}
		p.hereString, p.heredocFor, p.heredocTab = false, p.cmd, strip
	case p.has("<(", p.i) || p.has(">(", p.i):
		p.i++ // process substitution: its "(" starts a new command
	default:
		p.i++
		if next := p.at(p.i); next == '>' || next == '&' || next == '|' {
			p.i++
		}
		p.skipWord = true
	}
}

// isDigits is Python's str.isdigit, for the fd before a redirect: decimal digits and the other characters Unicode
// gives a digit value, such as superscripts and circled digits.
func isDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) && !strings.ContainsRune(otherDigits, r) {
			return false
		}
	}
	return s != ""
}

// otherDigits are the characters outside Unicode category Nd that Python's str.isdigit accepts (Unicode 15).
const otherDigits = "²³¹፩፪፫፬፭፮፯፰፱᧚⁰⁴⁵⁶⁷⁸⁹₀₁₂₃₄₅₆₇₈₉①②③④⑤⑥⑦⑧⑨⑴⑵⑶⑷⑸⑹⑺⑻⑼⒈⒉⒊⒋⒌⒍⒎⒏⒐⓪⓵⓶⓷⓸⓹⓺⓻⓼⓽⓿❶❷❸❹❺❻❼❽❾" +
	"➀➁➂➃➄➅➆➇➈➊➋➌➍➎➏➐➑➒𐩀𐩁𐩂𐩃𐹠𐹡𐹢𐹣𐹤𐹥𐹦𐹧𐹨𑁒𑁓𑁔𑁕𑁖𑁗𑁘𑁙𑁚🄀🄁🄂🄃🄄🄅🄆🄇🄈🄉🄊"

func (p *parser) wordPart(ch rune) {
	w := p.buf()
	switch {
	case ch == '\\':
		if p.has("\\\n", p.i) {
			if w.text == "" {
				p.word = nil
			}
		} else {
			w.text += p.sub(p.i+1, p.i+2)
		}
		p.i += 2
	case ch == '\'':
		end := p.closing('\'', p.i+1)
		w.text += p.sub(p.i+1, end)
		p.quoted = true
		p.i = end + 1
	case p.has("$'", p.i):
		end := p.i + 2
		for p.sub(end, end+1) != "'" {
			if end >= len(p.s) {
				panic(syntaxError("unterminated quote"))
			}
			if p.s[end] == '\\' {
				end += 2
			} else {
				end++
			}
		}
		w.text += p.sub(p.i+2, end)
		p.quoted = true
		p.i = end + 1
	case ch == '"':
		p.quoted = true
		p.doubleQuoted(w)
	case ch == '$' || ch == '`':
		p.expansion(w)
	default:
		w.text += string(ch)
		p.i++
	}
}

func (p *parser) doubleQuoted(w *word) {
	p.i++
	for {
		if p.i >= len(p.s) {
			panic(syntaxError("unterminated quote"))
		}
		switch ch := p.s[p.i]; ch {
		case '"':
			p.i++
			return
		case '\\':
			next := p.sub(p.i+1, p.i+2)
			if next == `"` || next == `\` || next == "$" || next == "`" {
				w.text += next
			} else {
				w.text += `\` + next
			}
			p.i += 2
		case '$', '`':
			p.expansion(w)
		default:
			w.text += string(ch)
			p.i++
		}
	}
}

// expansion consumes $x, ${x}, $(cmd) or `cmd`; the commands inside run, so they are parsed too.
func (p *parser) expansion(w *word) {
	start := p.i
	var end int
	switch {
	case p.s[start] == '`':
		end = start + 1
		for p.sub(end, end+1) != "`" {
			if end >= len(p.s) {
				panic(syntaxError("unterminated backtick"))
			}
			if p.s[end] == '\\' {
				end += 2
			} else {
				end++
			}
		}
		p.cmds = append(p.cmds, parse(strings.ReplaceAll(p.sub(start+1, end), "\\`", "`"))...)
		end++
	case p.has("$(", start):
		end = p.closingParen(start + 2)
		p.cmds = append(p.cmds, parse(p.sub(start+2, end))...)
		end++
	case p.has("${", start):
		end = p.parameterEnd(start + 2)
	default:
		end = start + 1
		if next := p.at(end); end < len(p.s) && isWordRune(next) {
			for end < len(p.s) && isWordRune(p.s[end]) {
				end++
			}
		} else if end < len(p.s) && strings.ContainsRune("!@#*?$-", next) {
			end++
		} else { // a lone $ is a literal
			w.text += "$"
			p.i = end
			return
		}
	}
	w.text += p.sub(start, end)
	w.literal = false
	p.i = end
}

// isWordRune is Python's \w.
func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

// parameterEnd is the index just past the } of a ${ whose body starts at i; a default value can hold a substitution.
func (p *parser) parameterEnd(i int) int {
	for i < len(p.s) {
		switch {
		case p.s[i] == '\\':
			i += 2
		case p.s[i] == '}':
			return i + 1
		case p.has("${", i):
			i = p.parameterEnd(i + 2)
		case p.has("$(", i):
			end := p.closingParen(i + 2)
			p.cmds = append(p.cmds, parse(p.sub(i+2, end))...)
			i = end + 1
		default:
			i++
		}
	}
	panic(syntaxError("unterminated ${"))
}

func (p *parser) closing(ch rune, start int) int {
	end := p.find(ch, start)
	if end < 0 {
		panic(syntaxError("unterminated " + string(ch)))
	}
	return end
}

// closingParen is the index of the ) closing a $( whose body starts at i, honouring quotes, nesting and heredocs.
func (p *parser) closingParen(i int) int {
	depth := 1
	for i < len(p.s) {
		switch ch := p.s[i]; {
		case ch == '\\':
			i += 2
			continue
		case ch == '\'':
			i = p.closing('\'', i+1)
		case ch == '"':
			i = p.closingDquote(i + 1)
		case ch == '<' && p.has("<<", i) && !p.has("<<<", i):
			i = p.skipHeredoc(i + 2)
			continue
		case ch == '(':
			depth++
		case ch == ')':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	panic(syntaxError("unterminated $("))
}

func (p *parser) closingDquote(i int) int {
	for i < len(p.s) {
		switch {
		case p.s[i] == '\\':
			i += 2
		case p.s[i] == '"':
			return i
		case p.has("$(", i):
			i = p.closingParen(i+2) + 1
		default:
			i++
		}
	}
	panic(syntaxError("unterminated quote"))
}

// skipHeredoc, from just after <<, returns the index just past the heredoc's terminator line.
func (p *parser) skipHeredoc(i int) int {
	rest := p.sub(i, len(p.s))
	m := heredocTag.FindStringSubmatchIndex(rest)
	if m == nil {
		return i
	}
	var delim string
	for g := 1; g <= 3; g++ {
		if m[2*g] >= 0 {
			delim = rest[m[2*g]:m[2*g+1]]
			break
		}
	}
	after := i + len([]rune(rest[:m[1]]))
	// The terminator is a whole line: blanks, the delimiter, blanks.
	for start := after; start <= len(p.s); start++ {
		if start > 0 && p.s[start-1] != '\n' {
			continue
		}
		end := p.find('\n', start)
		if end < 0 {
			end = len(p.s)
		}
		line := p.sub(start, end)
		for k := 0; ; k++ {
			if strings.HasPrefix(line[k:], delim) && strings.Trim(line[k+len(delim):], " \t") == "" {
				return end
			}
			if k >= len(line) || (line[k] != ' ' && line[k] != '\t') {
				break
			}
		}
	}
	return after
}

func (p *parser) readHeredocs() {
	for _, h := range p.heredocs {
		var lines []string
		for p.i < len(p.s) {
			end := p.find('\n', p.i)
			if end < 0 {
				end = len(p.s)
			}
			line := p.sub(p.i, end)
			p.i = min(end+1, len(p.s))
			if line == h.delim || h.strip && strings.TrimLeft(line, "\t") == h.delim {
				break
			}
			lines = append(lines, line)
		}
		body := strings.Join(lines, "\n")
		h.cmd.stdin = append(h.cmd.stdin, body)
		if !h.quoted { // substitutions in an unquoted heredoc run
			p.cmds = append(p.cmds, parse(`"`+strings.ReplaceAll(body, `"`, `\"`)+`"`)...)
		}
	}
	p.heredocs = nil
}

// resolve returns the command name and argument words, past reserved words, assignments and wrappers like sudo or
// timeout.
func resolve(words []*word) (string, []*word) {
	i := 0
	for i < len(words) {
		text := words[i].text
		if reserved[text] || assignment.MatchString(text) {
			i++
			continue
		}
		name := basename(text)
		valueFlags, wrapper := wrappers[name]
		if !wrapper {
			return name, words[i+1:]
		}
		i++
		if name == "command" {
			for _, w := range words[i:] {
				if w.text == "-v" || w.text == "-V" {
					return name, words[i:]
				}
			}
		}
		for i < len(words) && strings.HasPrefix(words[i].text, "-") {
			flag := []rune(words[i].text)
			i++
			if len(flag) == 2 && strings.ContainsRune(valueFlags, flag[1]) {
				i++
			}
		}
		if name == "timeout" && i < len(words) {
			i++ // the duration
		}
	}
	return "", nil
}

func basename(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}

// afterFlags is the index of the first argument after the flags of a getopt-style command, at most len(args).
func afterFlags(args []*word, valueFlags string) int {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") && len([]rune(args[i].text)) > 1 {
		flag := []rune(args[i].text)
		i++
		if string(flag) == "--" {
			break
		}
		if strings.HasPrefix(string(flag), "--") {
			continue
		}
		for pos := 1; pos < len(flag); pos++ {
			if strings.ContainsRune(valueFlags, flag[pos]) {
				if pos == len(flag)-1 {
					i++
				}
				break
			}
		}
	}
	return min(i, len(args))
}

func judgeKill(args []*word, scriptHasFinder bool) string {
	for _, a := range args {
		switch a.text {
		case "-0", "-l", "-L", "--list", "--table":
			return "" // a liveness check or a signal list; nothing is signalled
		}
	}
	for _, a := range args {
		if a.text == "-1" {
			return "`kill -1` can signal every process"
		}
	}
	var targets []*word
	flagsDone := false
	for i := 0; i < len(args); {
		a := args[i]
		i++
		switch {
		case !flagsDone && a.text == "--":
			flagsDone = true
		case !flagsDone && (a.text == "-s" || a.text == "-n" || a.text == "--signal"):
			i++
		case flagsDone || !strings.HasPrefix(a.text, "-"):
			targets = append(targets, a)
		}
	}
	for _, t := range targets {
		if t.literal && t.text == "0" {
			return "`kill 0` signals this shell's whole process group"
		}
		if !t.literal && t.text != "$!" && scriptHasFinder {
			return "a kill of a variable or substitution beside pgrep, ps or similar may hit unverified PIDs"
		}
	}
	return ""
}

func judge(c *cmd, hasFinder bool, depth int) string {
	name, args := resolve(c.words)
	switch {
	case killers[name]:
		return fmt.Sprintf("`%s` kills by name or pattern", name)
	case name == "kill":
		return judgeKill(args, hasFinder)
	case name == "fuser":
		for _, a := range args {
			if fuserK.MatchString(a.text) {
				return "`fuser -k` kills whatever holds the file or port"
			}
		}
	case name == "xargs":
		rest := args[afterFlags(args, xargsValueFlags):]
		if inner, _ := resolve(rest); inner == "kill" || killers[inner] {
			return fmt.Sprintf("`xargs %s` kills PIDs that nobody verified", inner)
		}
		return judgeWords(rest, hasFinder, depth)
	case name == "find":
		for i, a := range args {
			switch a.text {
			case "-exec", "-execdir", "-ok", "-okdir":
				rest := args[i+1:]
				if inner, _ := resolve(rest); inner == "kill" {
					return "`find -exec kill` kills PIDs that nobody verified"
				}
				if reason := judgeWords(rest, hasFinder, depth); reason != "" {
					return reason
				}
			}
		}
	case name == "eval" || name == "watch":
		return check(join(args), depth+1)
	case name == "systemctl":
		for _, verb := range []string{"stop", "restart", "kill"} {
			for i, a := range args {
				if a.text != verb {
					continue
				}
				for _, t := range args[i+1:] {
					if glob.MatchString(t.text) {
						return fmt.Sprintf("`systemctl %s` needs an exact unit, not a glob", verb)
					}
				}
				break
			}
		}
	case shells[name]:
		for i, a := range args {
			if shellC.MatchString(a.text) && i+1 < len(args) {
				return check(args[i+1].text, depth+1)
			}
		}
		for _, a := range args {
			if !strings.HasPrefix(a.text, "-") {
				return "" // a script file: out of sight
			}
		}
		return judgeStdin(c, depth)
	case name == "ssh":
		rest := args[afterFlags(args, sshValueFlags):]
		if len(rest) <= 1 {
			return judgeStdin(c, depth)
		}
		remote := join(rest[1:])
		if reason := check(remote, depth+1); reason != "" {
			return reason
		}
		remoteCmds, ok := tryParse(remote)
		if !ok { // the VM's shell rejects it too
			return ""
		}
		// `ssh vm 'cd x; bash -s' <<EOF`: the heredoc runs on the VM
		for _, rc := range remoteCmds {
			if name, _ := resolve(rc.words); shells[name] {
				return judgeStdin(c, depth)
			}
		}
	}
	return ""
}

func join(words []*word) string {
	texts := make([]string, len(words))
	for i, w := range words {
		texts[i] = w.text
	}
	return strings.Join(texts, " ")
}

func judgeWords(words []*word, hasFinder bool, depth int) string {
	return judge(&cmd{words: words}, hasFinder, depth)
}

// stdinTexts are the texts fed to a shell, which runs them as commands: a heredoc, a here-string, or an echo or cat piped in.
func stdinTexts(c *cmd) []string {
	texts := append([]string{}, c.stdin...)
	if prev := c.prev; prev != nil {
		texts = append(texts, prev.stdin...)
		if name, args := resolve(prev.words); name == "echo" || name == "printf" {
			texts = append(texts, join(args))
		}
	}
	return texts
}

func judgeStdin(c *cmd, depth int) string {
	for _, text := range stdinTexts(c) {
		if reason := check(text, depth+1); reason != "" {
			return reason
		}
	}
	return ""
}

// check returns why the shell text must not run, or "".
func check(text string, depth int) (reason string) {
	if depth > 8 {
		if fallback.MatchString(text) {
			return "shell text nested too deeply to check"
		}
		return ""
	}
	// Any failure, a crash included, falls back to the regexp: a crash would let the command run.
	defer func() {
		if recover() != nil {
			reason = ""
			if fallback.MatchString(text) {
				reason = "shell text that cannot be parsed appears to kill by pattern"
			}
		}
	}()
	cmds := parse(text)
	hasFinder := false
	for _, c := range cmds {
		if name, _ := resolve(c.words); finders[name] {
			hasFinder = true
			break
		}
	}
	for _, c := range cmds {
		if reason := judge(c, hasFinder, depth); reason != "" {
			return reason
		}
	}
	return ""
}
