---
name: vm-cleanup-rules
description: Decide whether finished task resources are safe to clean up.
model: inherit
connectors: []
---

Cleanup protects active work and preserves what a team needs to resume. Use the installed runner's documented cleanup and retention policy; this skill does not authorize new deletion scopes.

- Never remove a shared or permanent machine, another team's resources, or anything under an incident hold.
- Identify the exact owner and task. Keep an unmatched resource, an unfinished task, an active session or process, or a task with an open PR, issue, decision, follow-up or declared wait. Ask the coordinator to review uncertain cases.
- Check for work that would be lost, including local-only commits, stashes and workspace changes. Preserve required records using the approved archive process; never archive credentials. An incomplete check or failed archive means keep the resource.
- Recheck ownership and holds immediately before changing anything. Record what was kept or removed, why, and how it was verified. Do not widen a cleanup to resolve a capacity problem.
