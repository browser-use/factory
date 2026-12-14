// Package slack posts and reads Slack messages through configured integrations
// that inject auth; it neither reads nor supplies a token. The read client allows
// only read methods. The bot checks that a conversation is not shared (including
// pending or unknown sharing) before posting; DMs must belong to its workspace.
// Customer messages sent as a person are authorized by the caller instead.
//
// The feed uses search to hear DMs, tags of the configured reader or bot, and
// conversations selected for issue filing. Search omits bot posts, so the feed
// also reads channel history as the bot for tags from other bots; those tags in
// threads are not seen. It separately reads the bot's DMs and group DMs, including
// replies in recent threads, using the sent log to identify the asking session.
// The reader's and bot's own messages are left out, except an admin's tag of the bot (the reader may be one), which is
// heard with that admin's desk. The cursor is the start of
// the last successful look; the overlap catches late indexing, and the inbox
// itself deduplicates across looks or retries. When switched off the feed neither
// reads nor advances the cursor. The log combines the inbox with sent records;
// there is no sent history from before recording started. It includes customer
// messages, so the caller controls access.
package slack
