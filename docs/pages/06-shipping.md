---
title: From task to production
description: "Every change takes the same path: brief, build, independent review, pull request, merge, staging, and a release a person approves."
---

Front desk writes the brief, an independent Codex review checks the change, and a person approves the release; the worker does everything else.

![A task becomes a brief, a worker builds it on its own VM, an independent Codex review and CI check it, the worker merges and verifies on staging, a person approves the release on a card, and production is watched.](./diagrams/shipping.svg)

## The steps

| Step | Who | Skill |
| --- | --- | --- |
| Brief | Front desk writes it from the person's ask | [`front-desk`](https://github.com/browser-use/factory/tree/main/skills/front-desk) |
| Build | The worker, in its own worktree, with a test that fails before the fix and passes after | [`bug-fix`](https://github.com/browser-use/factory/tree/main/skills/bug-fix) |
| Review | An independent Codex review; the worker fixes or answers every finding | [`bug-fix`](https://github.com/browser-use/factory/tree/main/skills/bug-fix) |
| Merge | The worker merges its own clean pull request | [`ship-pr`](https://github.com/browser-use/factory/tree/main/skills/ship-pr) |
| Staging | The worker checks the real behaviour, not just a healthy deploy | [`ship-pr`](https://github.com/browser-use/factory/tree/main/skills/ship-pr) |
<<<<<<< HEAD
| Release | A person approves on a card; your own deploy hook from `factory.config` (a command or a GitHub Actions workflow) ships it | [`release`](https://github.com/browser-use/factory/tree/main/skills/release) |
| Watch | Health is compared with the minutes before the deploy and with recent releases; a confirmed regression rolls back to the last healthy release when a rollback hook is set, or goes to a person | [`release-watch`](https://github.com/browser-use/factory/tree/main/skills/release-watch) |
=======
| Release | A person approves on a card; your own deploy hook from `factory.config` ships it | [`release`](https://github.com/browser-use/factory/tree/main/skills/release) |
| Watch | Health is compared with the minutes before the deploy and with recent releases; a confirmed regression rolls back to the last healthy release when automatic rollback is on and there is one; otherwise, or if the rollback fails, it goes to a person | [`release-watch`](https://github.com/browser-use/factory/tree/main/skills/release-watch) |
>>>>>>> oss-generalize-phase1

## Ask for it

> The cards page shows yesterday's cards after a refresh. Find out why, fix it, get it reviewed and merge it once CI passes.

> Release main to production with our deploy workflow. Post me a card with what's in it and wait for my approval.
