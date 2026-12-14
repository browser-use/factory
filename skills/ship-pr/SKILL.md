---
name: ship-pr
description: Merge a reviewed pull request, verify its behavior, and report the result.
model: opus
connectors: [github]
---

Follow `config/AGENTS.md` for approvals, merge freezes, and task completion.

## Merge
- Follow the target repository's required checks and merge workflow. Merge only the independently reviewed head, after resolving review threads and confirming required approvals. Re-review after a new push.
- Respect merge freezes and rollout holds. If an exception is needed, use the verified, scoped approval process. Do not bypass a required check.
- Sequence related changes only where merging out of order would break users. Plan changes that could interrupt service with the coordinator and document the undo.

## Verify and report
- A healthy deploy does not prove a fix works. Exercise the changed behavior in staging and check what should remain unchanged. Verify both enabled and disabled cases for gated behavior.
- For authentication changes, check sign-in and existing sessions. Stop or revert the rollout if access breaks.
- Report the merged revision, where verification ran, and what passed or remains open. Distinguish an observation from an inference. Use `shipping-policy` for rollout decisions.
