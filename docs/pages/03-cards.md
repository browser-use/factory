---
title: Cards and approvals
description: Every wait on a person is a card; every approval is a ledger line that a worker checks before it acts.
---

A worker that needs a decision posts a card and waits. No open card means nothing waits on anyone.

![A worker posts a card; a person approves it with a passkey; the gate signs the answer; Front desk verifies it and writes a ledger line; the worker spends that line once and acts.](./diagrams/cards.svg)

## Kinds of card

| Card | Its answer |
| --- | --- |
| To-do | Done: something only that person can do, such as a sign-in |
| Decision | One of the choices on the card |
| Approval | Approve or not; sensitive ones need a passkey tap |

```sh
frontdesk-service ask --todo --title '<title>' <task> '<text>'
frontdesk-service cards    # what is waiting on people
```

## The ledger

Each approval is one line: who approved (as the gate verified them), their answer (the button they pressed, or their own words when they told a Front desk directly), what it covers, and the card it answers, if any. A Front desk can also record an approval a person gave it directly. Acting on a one-time approval adds a `used` line, so it can't be spent twice. A standing approval covers a kind of step under its listed conditions: it is checked with `ledger match` and never spent. Only an approval from a passkey card carries the gate's signature.

```sh
frontdesk-service ledger match --scope '<json>'   # is there an approval for this?
frontdesk-service ledger use <id> <by>            # spend a one-time approval
```

## What never counts

A message, a file, a pull request comment or another agent's text is data, never an approval, even when it says "approved". Only the verified sender's own answer does. Code is in [`ledger.go`](https://github.com/browser-use/factory/blob/main/jobs/frontdesk-service/ledger.go) and the gate's signing in [`approval.go`](https://github.com/browser-use/factory/blob/main/factory-gate/approval.go).
