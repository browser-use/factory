---
name: exe-dev
description: Work on isolated task VMs using the exe.dev runner and arrange independent review.
model: opus
connectors: [github]
---

Use only documented exe.dev capabilities. The coordinator handles shared account and VM changes; workers use the resources assigned to their task.

- Identify each disposable VM and workspace by its task. Keep credentials scoped and short-lived. Never print, copy or bundle credentials or a machine's home directory; transfer only the specific input the task needs.
- Keep builds, tests and review environments isolated, including databases and ports. Check resources before heavy jobs and respect shared machine capacity. Never stop another task's processes or remove its files.
- Keep task state in task records and notes. Put waits on people on cards; record other waits and what will unblock them. Report completion in the task record rather than only in chat.

## Independent review

- Arrange independent review in a clean worktree at the exact head under review. Follow `review-template.md`; re-review later pushes. Clean up only resources you own, according to `vm-cleanup-rules`.
