---
title: Hosted Mac minis
description: Mac and iOS work runs on rented Mac minis that agents reach only through the broker, with every job in a throwaway macOS VM.
---

Agents never log in to them: they send a task through the [agent broker](./broker), and the Mac's own Codex runs each job.

![Front desk sends tasks through the agent broker to a release Mac and a build Mac; each job runs in a fresh throwaway macOS VM; steps in the gates file wait for a passkey approval.](./diagrams/mac-minis.svg)

## Two Macs, two jobs

We run two; one works too.

- **Release Mac**: holds the signing keys, so only it signs, notarises and releases.
- **Build Mac**: runs checks, tests and builds. When it is busy or down, the release Mac takes its jobs.

## Every job gets a fresh VM

A job clones one base macOS image with [Tart](https://tart.run), runs, returns its result and is deleted. The Mac's own sign-ins and files never enter it. [`build-image.sh`](https://github.com/browser-use/factory/blob/main/mac-setup/build-image.sh) builds the base image; the job runner itself is not published yet.

## Passkey first

Set `AGENT_APPROVER`, `AGENT_APPROVAL_FROM` and `AGENT_GATES` in the Mac's config, and the steps the gates file lists, such as money, deletes or one-way production steps, run only with an approval the gate signed after a person's passkey tap. Everything else runs on its own.

These settings are off in the example config. Until you set them, the Mac runs every step it is asked to, so set them before you give it signing keys or production access.

## Set up a Mac

A person spends about 15 minutes once: first login, automatic login, and the privacy grants. One rerunnable script does the rest.

```sh
mac-setup/setup.sh check        # PASS, FAIL or PERSON for each step
mac-setup/setup.sh run          # safe to rerun; a finished Mac says 0 changed
mac-setup/setup.sh reboot-test  # then check again over SSH
```

The agent guide is the [`mac-setup` skill](https://github.com/browser-use/factory/blob/main/skills/mac-setup/SKILL.md).
