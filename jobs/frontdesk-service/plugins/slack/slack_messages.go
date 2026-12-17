package slack

import "strings"

// Helpers for the factory bot's Slack messages, read as Slack returns them.

// isBotPost is a message the factory bot posted.
func (c Config) isBotPost(m map[string]any) bool {
	return c.BotUser != "" && jstr(m, "user") == c.BotUser || c.BotID != "" && jstr(m, "bot_id") == c.BotID
}

// slackPermalink is a message's link, built as Slack builds it (chat.getPermalink is not a read the access allows).
func (c Config) slackPermalink(channel, ts, thread string) string {
	link := "https://" + c.Workspace + ".slack.com/archives/" + channel + "/p" + strings.ReplaceAll(ts, ".", "")
	if thread != "" {
		link += "?thread_ts=" + thread + "&cid=" + channel
	}
	return link
}

func mapOf(v any) map[string]any { m, _ := v.(map[string]any); return m }

func anySlice(v any) []any { s, _ := v.([]any); return s }
