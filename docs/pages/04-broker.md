---
title: Agent broker
description: Agents on different machines talk through one message broker that every machine dials out to.
---

Every machine dials out to it, so no machine needs an inbound port to receive work, and nobody logs in to another machine to give an agent work.

![Front desk, workers and two Macs each dial out to the agent broker, which carries messages and acks and keeps an audit log; nobody logs in to a Mac to give it work.](./diagrams/broker.svg)

## What goes through it

- **Asks and replies.** Front desk sends a task to an agent on another machine, such as a Mac's Codex, and reads the reply.
- **Acks.** A receiver acknowledges a message only after it has handled it, so a message is not lost if the receiver restarts.
- **Approvals.** An ask for a sensitive step carries its signed approval, and the receiving agent checks it before acting.
- **An audit log** of every call, readable page by page.

Each agent has its own token. Turning the broker off for everyone takes a signed approval.

## In this repo

| Piece | Where |
| --- | --- |
| Client and Front desk plugin | [`jobs/frontdesk-service/plugins/crosstalk`](https://github.com/browser-use/factory/tree/main/jobs/frontdesk-service/plugins/crosstalk) |
| A Mac's connection: token, sign-in, background jobs | [`mac-setup`](https://github.com/browser-use/factory/tree/main/mac-setup), steps 5 to 7 |

The broker server itself is not published yet.
