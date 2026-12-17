---
name: release
description: Ship a reviewed revision to production with the install's own deploy hook from factory.config, after a person approves it on a card, then watch it. Use when asked to release, deploy or roll back.
model: opus
connectors: [github]
---

# Release

The factory does not own the deploy. `factory.config` (`~/.config/factory/factory.config`) declares the commands that deploy and roll back, and `frontdesk-service release` runs them. By convention only one session runs releases (Factory main by default); the command does not enforce it, so a worker never runs `release deploy` or `release rollback`.

## Before you start
- `frontdesk-service release check` must pass: it shows the deploy and rollback commands and probes health once. If it fails, fix factory.config or tell the person what is missing (install guide, factory.config); never improvise a deploy command.
- Pick the revision: the tip of `release.branch` in `release.repo`, unless the person named one. Use the full SHA.

## Gate
1. Every required check on the SHA is green (`gh api repos/<repo>/commits/<sha>/check-runs`). A red or pending check stops the release.
2. Each change in it that needed staging was verified there (skill `ship-pr`).
3. Post one approval card (skill `cards`): the SHA, what changed since the last release (`git log --oneline <last healthy>..<sha>`, the last healthy SHA is in `~/.local/state/factory/releases.jsonl`), and the undo ("automatic rollback to <last healthy SHA>", or "no rollback: a person rolls back"). Never paste the hook commands into a card. Wait for the approval; spend it when you act.

## Ship and watch
Run `frontdesk-service release deploy <sha>` as a background command and wait for it to exit. It samples a baseline, runs the deploy hook (a command with `SHA` and `PREVIOUS_SHA` in its environment, or a GitHub Actions workflow it dispatches and follows), then watches health for `health.watch_minutes` (skill `release-watch`). Its exit code is the result:

| Exit | Meaning | Do |
|---|---|---|
| 0 | Deployed and healthy through the watch | Post the result in the releases channel (skill `slack`); mark the tasks shipped |
| 2 | Confirmed regression, rolled back | Incident post (skill `slack`), then find the cause in a new task |
| 3 | Confirmed regression, no rollback ran (none configured, turned off, or it failed) | A card to an admin now, with the output; incident post |
| 4 | The deploy hook failed | It may have changed production before failing: check what is live, then a card with the output; never re-run it on your own |
| 1 | Something else failed | Read the output: if it says "deploying", the release went out (for example healthy but its history was not saved); fix the cause before the next release |

A person can ask for a rollback at any time: `frontdesk-service release rollback` (to the last healthy release). It is pre-approved only for a confirmed regression; otherwise it needs their word.
