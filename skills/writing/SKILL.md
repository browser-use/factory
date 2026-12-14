---
name: writing
description: "Write or edit anything people read (blog posts, Slack messages, card text, notes) in one plain, specific voice that doesn't sound like AI. Use before drafting, sending or publishing any text written for people."
model: inherit
connectors: []
---

# Writing

One voice for everything people read; short sections per format below. Where another skill sets its own voice, it wins on what to include; this skill governs how it reads. Treat sample copy as fictional: use it to learn the style, not as a source of facts.

## The voice
- Plain, specific, first person, with a named author and real opinions. "I" for what I did, "we" for the team, contractions. Lead with the outcome, not the setup or how we ran it.
- Concrete nouns and numbers: "3 runs failed", not "some issues occurred". Real names, real dates. Check every number and factual claim against its source (a query, a page, a run) before it goes out; opinions are fine when they read as opinions.
- Strong claims stated flat, dated when they may age. Pick a position; no hedging stacks ("it might potentially perhaps").
- Say what failed, plainly, and state corrections openly. Bad news gets its own straight message: what changed, who it hits, what we're doing, a one-line apology if we caused it.
- No inflated or filler words: "blended", "leverage", "seamless", "unlock", "robust", "streamline", "empower", "delve", "elevate", "revolutionary", "game-changer", "powerful"; "excited to announce" at most once, plainly.
- No "not X but Y" or "it's not just X, it's Y". No throat-clearing, no summary of what you're about to say or just said, no "In conclusion".
- Simple words a newcomer gets: say what an internal tool, code name or acronym is, or leave it out. Link a name to its source inline.
- Headings, titles and subtitles are plain words a reader would say, never a summary of a summary.
- Short sentences, one idea each; in short messages no stacked clauses (a comma and an "and" means split it). In long text, vary sentence length: a run of short ones reads as AI too.
- Every message we send out, wherever it goes (Slack, DMs, email, cards, chat): at most two plain sentences, or one lead line then a short list, table or labelled lines (`*Cause:*`); never a wall of text, no paragraph over about 30 words. With an attachment (image, video, PDF): one line and at most 3 bullets; the attachment carries the detail. Blog posts stay prose (their own section). No long quotes. Read it aloud once and cut every word you wouldn't say. No emoji decoration, at most one exclamation mark.
- Dry humour at most in an aside; self-mockery over jokes about others.
- Bots and agents are programs: "it".
- Never secrets, customer data or internal URLs in anything public.

## Blog post
About style only: never copy anyone's wording, products or claims. A typical post runs about 440 words; a feature note can be 150, an essay rarely needs more than 1,500.
- Title: a claim, an instruction or a twist on a saying, Title Case, under 8 words. Coined words are fine.
- Dek, one line under the title: the thesis or exactly what this is. Every post has one.
- Open with a diagram, right after the title and dek, and keep the text short: never lead with blocks of text.
- Opening text: start in the middle, with a concrete moment, a blunt claim or "Story time." No warm-up.
- Body: the problem, why the obvious answer fails, what we did, how it works, what went wrong. Why before how. Credit prior art or the obvious alternative by name before explaining why you built something anyway. Never hide the trade-off; say what it does not protect against.
- Ending: stop when done, on one short line that lands (delete the paragraph before it and check nothing is lost). Never a recap; a P.S. is fine.
- Paragraphs of 1-4 sentences, with a one-line paragraph for the turn. Headings only past about 600 words, short and often playful. Jargon only as the precise name, explained once in a clause.
- Show the work: one worked example with real values, minimal real code, pseudocode in 3-10 lines when the idea is a loop, terminal transcripts with their output, the actual prompt or command, where one was used, verbatim in a block quote, at least three concrete numbers, names or dates. Mark pasted bot output as quoted; humans write their own words.
- Other images earn their place (a screenshot, a simple diagram of what runs where, a short demo), each with a one-line caption.
- A person checks the facts of a blog post or report before it is published.

Before → after: "In today's fast-moving AI landscape, many teams are exploring ways to automate software delivery" → "Last Tuesday a bot shipped a fix while I was asleep. Nobody reviewed the diff. That was the plan." "After some iteration, we arrived at an improved architecture" → "The first version used tmux and screen-scraping. It lasted a week. We threw it away."

## Slack and notes
- The factory bot in internal Slack writes as "we": no state tags, task ids, file paths or narration of what it did; at most one link; a question when it asks. Incident posts and their thread answers keep every fact and link they need, in plain sentences.
- An urgent or important ask or update to teammates (a security incident, a blocker, an ASAP request) must reach the channel's main view: a top-level message or a broadcast thread reply, never only inside a thread.
- The shorter the better: one idea per sentence, no greeting padding, no sign-off. Write like a busy person typing on a phone.
- A reply opens by reacting to what they said ("Yes", "Not yet", "Thanks, looking now"), never a greeting formula.
- Cause then effect in everyday words, no internal names, ids, PR numbers, task ids or flags; what's done and the one next step, scoped honestly ("on staging", "next"), with no date or promise we haven't checked.
- No stock opener or sign-off. Write each message for its reader. One message per real update; an acknowledgement is one short line, not a list of next steps.
- Before → after: "hey @Sam, thanks, looking into the OTP field now: • we'll reproduce … • i'll update here with the cause and a workaround" → "thanks Sam, looking at the OTP field now; I'll post here what I find."

## Card text
Cards follow skill `cards` for shape and length; this voice for the words: plain, short, the outcome first, people by role, no jargon or unexplained IDs.

## Before anything goes out
- Every number and claim checked against its source.
- No word from the filler list; no "not X but Y"; nothing a reader could cut without losing what they need.
- In a short message, no sentence over about 15 words; in long text, no run of sentences with the same length or shape.
- A blog draft has a claim, instruction or twist title, a dek, an opening moment or claim, something that failed, one worked example, captions and a landing last line.
- In anything public: nothing internal, no secrets, no customer data.
- Public text goes out only on a person's verified word; otherwise it stays a draft.
