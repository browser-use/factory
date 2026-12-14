package main

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

const copyRule = "Never copy / or the whole home directory, which holds SSH keys and tokens; copy named files or folders."

var (
	// The short flags of each copy command, and the long flags of rsync and cp, that take a value.
	copyValueFlags = map[string]string{"rsync": "efTBM", "scp": "cFiJloPSDX", "cp": "St"}
	copyValueLongs = set("--exclude", "--include", "--filter", "--files-from", "--exclude-from", "--include-from", "--rsh",
		"--rsync-path", "--temp-dir", "--partial-dir", "--link-dest", "--compare-dest", "--copy-dest", "--backup-dir",
		"--suffix", "--chmod", "--chown", "--usermap", "--groupmap", "--log-file", "--log-file-format", "--password-file",
		"--out-format", "--timeout", "--contimeout", "--port", "--sockopts", "--bwlimit", "--max-size", "--min-size",
		"--max-delete", "--block-size", "--checksum-choice", "--compress-choice", "--info", "--debug", "--modify-window",
		"--iconv", "--remote-option", "--target-directory", "--stop-after", "--stop-at")
	// $HOME names the home directory however it is written: ${HOME:?}, ${HOME:-x}, ${HOME#x}.
	homeVar = regexp.MustCompile(`\$\{HOME\b[^}]*\}|\$HOME\b`)
	// ${VAR:-word}, ${VAR:+word}, ${VAR:=word} (with or without the colon) may stand for their literal word.
	defaultValue = regexp.MustCompile(`\$\{[\p{L}\p{N}_]+:?[-+=]([^{}]*)\}`)
	expansions   = regexp.MustCompile("\\$\\{[^}]*\\}|\\$\\([^)]*\\)|`[^`]*`|\\$[\\p{L}\\p{N}_]+|\\$[!@#*?$-]")
)

// checkCopy returns why the shell text copies a literal /, home or empty path, or ""; a variable is trusted to hold a value.
func checkCopy(text string) string {
	cmds, ok := tryParse(text)
	if !ok {
		return ""
	}
	for _, c := range cmds {
		name, args := resolve(c.words)
		reason := ""
		switch {
		case name == "eval":
			reason = checkCopy(join(args))
		case shells[name]:
			texts := stdinTexts(c)
			for i, a := range args {
				if shellC.MatchString(a.text) && i+1 < len(args) {
					texts = append(texts, args[i+1].text)
				}
			}
			for _, text := range texts {
				if reason = checkCopy(text); reason != "" {
					break
				}
			}
		case copyValueFlags[name] != "":
			reason = judgeCopy(name, args)
		}
		if reason != "" {
			return reason
		}
	}
	return ""
}

// literalDefaults replaces each ${VAR:-word}, ${VAR:+word} or ${VAR:=word} with its word, all quoting removed, innermost first, so a nested or quoted
// default of / still reads as /.
func literalDefaults(src string) string {
	for {
		next := defaultValue.ReplaceAllStringFunc(src, func(m string) string {
			return strings.NewReplacer("$'", "", `"`, "", "'", "", `\`, "").Replace(defaultValue.FindStringSubmatch(m)[1])
		})
		if next == src {
			return src
		}
		src = next
	}
}

func judgeCopy(name string, args []*word) string {
	var paths []*word
	recursive, flagsDone, target := name != "cp", false, false
	for i := 0; i < len(args); i++ {
		a := args[i].text
		switch {
		case flagsDone || !strings.HasPrefix(a, "-") || a == "-":
			paths = append(paths, args[i])
		case a == "--":
			flagsDone = true
		case strings.HasPrefix(a, "--"):
			long, _, hasValue := strings.Cut(a, "=")
			recursive = recursive || a == "--recursive" || a == "--archive"
			target = target || long == "--target-directory"
			if copyValueLongs[long] && !hasValue {
				i++
			}
		default:
			flags := a[1:]
			if v := strings.IndexAny(flags, copyValueFlags[name]); v >= 0 {
				if v == len(flags)-1 {
					i++ // the flag's value is the next word
				}
				target = target || name == "cp" && flags[v] == 't'
				flags = flags[:v]
			}
			recursive = recursive || strings.ContainsAny(flags, "rRa")
		}
	}
	if !target && len(paths) > 0 {
		paths = paths[:len(paths)-1] // the last path is the destination
	}
	if !recursive || len(paths) == 0 {
		return ""
	}
	for _, p := range paths {
		src := p.text
		if !p.literal {
			src = homeVar.ReplaceAllString(src, "~")
			src = expansions.ReplaceAllString(literalDefaults(src), "x")
		}
		if host, _, remote := strings.Cut(src, ":"); remote && host != "" && !strings.Contains(host, "/") {
			continue // a path on another machine
		}
		switch clean := path.Clean(strings.TrimRight(src, "*")); {
		case src == "" || clean == "/":
			return fmt.Sprintf("`%s` source `%s` is / or empty", name, p.text)
		case name != "cp" && (clean == "~" || clean == "~exedev" || clean == "/home" || clean == "/home/exedev"):
			return fmt.Sprintf("`%s` source `%s` copies the whole home directory off this machine", name, p.text)
		}
	}
	return ""
}
