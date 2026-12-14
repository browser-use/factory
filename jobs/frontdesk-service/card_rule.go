package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var cardRuleStages = []string{"off", "count", "cards", "strict"}

const cardRuleConfigPath = "factory-notes/card-rule.json"

type cardRuleConfig struct {
	Stage   string   `json:"stage"`
	Off     []string `json:"off"`
	modTime time.Time
}

func readCardRule(home string) cardRuleConfig {
	if home != "" {
		if file, err := os.DirFS(home).Open(cardRuleConfigPath); err == nil {
			defer func() { _ = file.Close() }()
			info, statErr := file.Stat()
			var cfg cardRuleConfig
			if raw, err := io.ReadAll(file); err == nil && statErr == nil &&
				json.Unmarshal(raw, &cfg) == nil && slices.Contains(cardRuleStages, cfg.Stage) {
				cfg.modTime = info.ModTime()
				return cfg
			}
		}
	}
	return cardRuleConfig{Stage: "off"}
}

func cardRuleStage(home string) string { return readCardRule(home).Stage }

func cardRulePart(home, part string) bool {
	return readCardRule(home).partOn(part)
}

func (cfg cardRuleConfig) partOn(part string) bool {
	return cardRuleAtLeast(cfg.Stage, "cards") && !slices.Contains(cfg.Off, part)
}

func cardRuleAtLeast(stage, want string) bool {
	wantIndex := slices.Index(cardRuleStages, want)
	return wantIndex >= 0 && slices.Index(cardRuleStages, stage) >= wantIndex
}

const chatQuestionSchema = `
CREATE TABLE IF NOT EXISTS chat_questions (
	reply_id TEXT PRIMARY KEY,
	desk     TEXT NOT NULL,
	task     TEXT NOT NULL DEFAULT '',
	at       TEXT NOT NULL,
	question TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS chat_questions_at ON chat_questions(at);
-- the report looks up the cards posted around each question by time alone
CREATE INDEX IF NOT EXISTS cards_by_posted ON cards(posted_at);`

func migrateCardRule(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		for _, column := range []struct{ table, name, alter string }{
			{"chat_questions", "card", `ALTER TABLE chat_questions ADD COLUMN card TEXT`},
			{"cards", "chat_answer", `ALTER TABLE cards ADD COLUMN chat_answer TEXT`},
		} {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, column.table, column.name).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				if _, err := tx.ExecContext(ctx, column.alter); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS chat_questions_card ON chat_questions(card) WHERE card IS NOT NULL;
			DROP TABLE IF EXISTS task_stalls;
			DROP TABLE IF EXISTS card_rule_wait_actions;`)
		return err
	})
}

// questionLookback is how far back a sync counts desk replies: a restart resets typedSince, but a reply from before it is
// still counted (its id keeps it to one row), so the days report doesnt drop what came before a restart.
const questionLookback = 24 * time.Hour

func (it Item) isDeskQuestionCandidate(since time.Time) bool {
	return it.ID != "" && it.Role == "front-desk" && it.Sender == frontDesk && !it.Running && !it.Hidden &&
		(it.At.After(since) || it.EditedAt.After(since))
}

func (s *store) recordChatQuestion(ctx context.Context, desk string, it Item, question string) error {
	_, err := s.writer.ExecContext(ctx, `INSERT OR IGNORE INTO chat_questions (reply_id, desk, task, at, question)
		VALUES (?, ?, ?, ?, ?)`, it.ID, desk, it.Task, it.At.UTC().Format(timeFormat), question)
	return err
}

var backtickRun = regexp.MustCompile("`+")

func stripInlineCode(text string) string {
	runs := backtickRun.FindAllStringIndex(text, -1)
	var prose strings.Builder
	start := 0
	for index := 0; index < len(runs); index++ {
		open := runs[index]
		for end := index + 1; end < len(runs); end++ {
			close := runs[end]
			if open[1]-open[0] == close[1]-close[0] {
				prose.WriteString(text[start:open[0]])
				start, index = close[1], end
				break
			}
		}
	}
	prose.WriteString(text[start:])
	return prose.String()
}

func chatQuestion(text string) string {
	var prose strings.Builder
	fence := ""
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		trimmed := strings.TrimSpace(line)
		if match := codeFence.FindStringSubmatch(trimmed); match != nil {
			switch {
			case fence == "":
				fence = match[1]
				prose.WriteByte('\n')
			case strings.HasPrefix(match[1], fence) && strings.TrimSpace(trimmed[len(match[0]):]) == "":
				fence = ""
			}
			continue
		}
		if fence == "" && !strings.HasPrefix(trimmed, ">") {
			prose.WriteString(line)
			prose.WriteByte('\n')
		}
	}
	var paragraph, last []string
	for line := range strings.SplitSeq(prose.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			paragraph = nil
		} else {
			paragraph = append(paragraph, line)
			last = paragraph
		}
	}
	question := strings.TrimSpace(strings.Join(last, "\n"))
	// the stored question keeps its code spans; only the check of its ending reads the prose without them
	ending := strings.TrimRightFunc(stripInlineCode(question), func(char rune) bool {
		return unicode.IsSpace(char) || strings.ContainsRune("*_)\"'’”‘“", char)
	})
	if !strings.HasSuffix(ending, "?") {
		return ""
	}
	runes := []rune(question)
	if len(runes) > 300 {
		return string(runes[:300])
	}
	return question
}
