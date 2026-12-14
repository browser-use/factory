---
title: Sessions
description: "Every agent is a background Claude Code or Codex session with one job: a Front desk per person, a coordinator, and one worker per task."
---

![Each person talks to their own Front desk, which writes a brief and starts a worker; workers run one task each on their own VM; Factory main supervises and hears from workers only about blockers.](./diagrams/sessions.svg)

## Who does what

| Session | Job | Skill |
| --- | --- | --- |
| Front desk | One per person: turns requests into briefs, starts workers, relays answers | [`front-desk`](https://github.com/browser-use/factory/tree/main/skills/front-desk) |
| Factory main | Supervises every session, owns status, decides what isn't a card | [`factory-main`](https://github.com/browser-use/factory/tree/main/skills/factory-main) |
| Worker | One task: build, review, pull request, merge, verify | [`bug-fix`](https://github.com/browser-use/factory/tree/main/skills/bug-fix), [`ship-pr`](https://github.com/browser-use/factory/tree/main/skills/ship-pr) |
| Skills session | Changes skills and rules by pull request; turns the day's lessons into skill edits each night | [`skills-session`](https://github.com/browser-use/factory/tree/main/skills/skills-session) |

## How a worker starts

```sh
frontdesk-service start <id> -title '<title>' -brief <file>
```

`start` records the task first, then starts the worker from its brief, so no worker runs without a task.

## Rules that keep it simple

- **One task per worker.** New work goes to a new worker, never to a busy one.
- **State lives outside the chat**: in the worker's notes, its task and the repo. A stopped worker resumes from them.
- **Sessions talk through the factory's messaging**, never by typing into each other's terminals.
- **The status page is worked out from what is running**, so no session keeps a row up to date by hand.
